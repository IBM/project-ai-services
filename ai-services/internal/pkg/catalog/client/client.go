// Package client provides an authenticated HTTP client for the AI Launchpad catalog API server.
// It handles authentication, automatic token refresh, and all API calls.
package client

import (
	"context"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/go-resty/resty/v2"
	"github.com/project-ai-services/ai-services/internal/pkg/catalog/config"
)

const (
	// tokenRefreshSkew is the window before the access token's expiry within
	// which a proactive refresh is triggered. If the token expires in less than
	// this duration it is considered "about to expire".
	tokenRefreshSkew = 30 * time.Second
)

// httpErrorMessage returns a concise description of an HTTP error response.
// A 503 from an OpenShift route means HAProxy could not reach the backing pod
// (catalog server is down or not yet started); in that case the raw body
// (which is an HTML error page) is suppressed in favour of an actionable message.
func httpErrorMessage(resp *resty.Response) string {
	if resp.StatusCode() == http.StatusServiceUnavailable {
		return "catalog server is unreachable (HTTP 503)"
	}

	return fmt.Sprintf("server returned HTTP %d: %s", resp.StatusCode(), resp.String())
}

// Client is an authenticated HTTP client for the catalog API server.
type Client struct {
	serverURL  string
	httpClient *resty.Client
	creds      config.Credentials
}

// LoginResponse is the JSON body returned by POST /api/v1/auth/login and POST /api/v1/auth/refresh.
type LoginResponse struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	TokenType    string `json:"token_type"`
}

// UserInfo is the JSON body returned by GET /api/v1/auth/me.
type UserInfo struct {
	ID       string `json:"id"`
	Username string `json:"username"`
	Name     string `json:"name"`
}

// New creates a Client using credentials loaded from the local config file.
// It refreshes the access token only when it is about to expire (within
// tokenRefreshSkew of its expiry time); otherwise the stored token is reused.
// The insecure flag from stored credentials determines whether TLS verification is performed.
func New(ctx context.Context) (*Client, error) {
	creds, err := config.Load()
	if err != nil {
		return nil, err
	}

	restyClient := resty.New().
		SetBaseURL(creds.ServerURL).
		SetAuthToken(creds.AccessToken)

	// Configure TLS settings based on the insecure flag from credentials
	if creds.Insecure {
		restyClient.SetTLSClientConfig(&tls.Config{
			InsecureSkipVerify: true,
		})
	}

	c := &Client{
		serverURL:  creds.ServerURL,
		httpClient: restyClient,
		creds:      creds,
	}

	if c.accessTokenNeedsRefresh() {
		if err := c.RefreshToken(ctx); err != nil {
			return nil, fmt.Errorf("refresh token: %w", err)
		}
	}

	return c, nil
}

// accessTokenNeedsRefresh returns true when the stored access token is missing,
// has an unknown expiry, or will expire within tokenRefreshSkew.
func (c *Client) accessTokenNeedsRefresh() bool {
	if c.creds.AccessToken == "" {
		return true
	}

	// Use the persisted expiry when available.
	if !c.creds.AccessTokenExpiry.IsZero() {
		return time.Until(c.creds.AccessTokenExpiry) < tokenRefreshSkew
	}

	// Fall back to parsing the JWT payload directly (no signature verification
	// needed – we only want the exp claim to decide whether to refresh).
	exp, err := jwtExpiry(c.creds.AccessToken)
	if err != nil {
		// Cannot determine expiry; refresh to be safe.
		return true
	}

	return time.Until(exp) < tokenRefreshSkew
}

// NewWithLogin creates a Client by performing a fresh login with username/password.
// The resulting tokens are saved to the local config file.
// If insecure is true, TLS certificate verification will be skipped.
func NewWithLogin(ctx context.Context, serverURL, username, password string, insecure bool) (*Client, error) {
	restyClient := resty.New().SetBaseURL(serverURL)

	// Configure TLS settings based on the insecure flag
	if insecure {
		restyClient.SetTLSClientConfig(&tls.Config{
			InsecureSkipVerify: true,
		})
	}

	c := &Client{
		serverURL:  serverURL,
		httpClient: restyClient,
	}

	resp, err := c.Login(ctx, username, password)
	if err != nil {
		return nil, err
	}

	c.creds = config.Credentials{
		ServerURL:    serverURL,
		AccessToken:  resp.AccessToken,
		RefreshToken: resp.RefreshToken,
		Insecure:     insecure,
	}

	// Update the auth token in the resty client
	c.httpClient.SetAuthToken(resp.AccessToken)

	// Best-effort: record the expiry so future calls can skip unnecessary refreshes.
	if exp, err := jwtExpiry(resp.AccessToken); err == nil {
		c.creds.AccessTokenExpiry = exp
	}

	if err := config.Save(c.creds); err != nil {
		return nil, fmt.Errorf("save credentials: %w", err)
	}

	return c, nil
}

// Login calls POST /api/v1/auth/login and returns the token pair.
func (c *Client) Login(ctx context.Context, username, password string) (LoginResponse, error) {
	var resp LoginResponse
	httpResp, err := c.httpClient.R().
		SetContext(ctx).
		SetBody(map[string]string{"username": username, "password": password}).
		SetResult(&resp).
		Post("/api/v1/auth/login")
	if err != nil {
		return LoginResponse{}, fmt.Errorf("login request: %w", err)
	}

	if httpResp.IsError() {
		return LoginResponse{}, fmt.Errorf("login failed: %s", httpErrorMessage(httpResp))
	}

	return resp, nil
}

// LoginWithMIQToken calls POST /api/v1/auth/token, passing the ManageIQ token in
// the Authorization header. Used by IBM Power Mission Control (Flow B).
func (c *Client) LoginWithMIQToken(ctx context.Context, miqToken string) (LoginResponse, error) {
	var resp LoginResponse
	httpResp, err := c.httpClient.R().
		SetContext(ctx).
		SetHeader("Authorization", "Bearer "+miqToken).
		SetResult(&resp).
		Post("/api/v1/auth/token")
	if err != nil {
		return LoginResponse{}, fmt.Errorf("token login request: %w", err)
	}

	if httpResp.IsError() {
		return LoginResponse{}, fmt.Errorf("token login failed: %s", httpErrorMessage(httpResp))
	}

	return resp, nil
}

// NewWithMIQToken creates a Client by exchanging a ManageIQ token for a Catalog API JWT.
// This is Flow B: used by IBM Power Mission Control which already holds a MIQ token.
// The resulting tokens are saved to the local config file exactly like NewWithLogin.
func NewWithMIQToken(ctx context.Context, serverURL, miqToken string, insecure bool) (*Client, error) {
	restyClient := resty.New().SetBaseURL(serverURL)
	if insecure {
		restyClient.SetTLSClientConfig(&tls.Config{InsecureSkipVerify: true}) //nolint:gosec
	}

	c := &Client{
		serverURL:  serverURL,
		httpClient: restyClient,
	}

	resp, err := c.LoginWithMIQToken(ctx, miqToken)
	if err != nil {
		return nil, err
	}

	c.creds = config.Credentials{
		ServerURL:    serverURL,
		AccessToken:  resp.AccessToken,
		RefreshToken: resp.RefreshToken,
		Insecure:     insecure,
	}
	c.httpClient.SetAuthToken(resp.AccessToken)

	if exp, err := jwtExpiry(resp.AccessToken); err == nil {
		c.creds.AccessTokenExpiry = exp
	}

	if err := config.Save(c.creds); err != nil {
		return nil, fmt.Errorf("save credentials: %w", err)
	}

	return c, nil
}

// RefreshToken calls POST /api/v1/auth/refresh using the stored refresh token
// and updates the in-memory credentials (and persists them to disk).
func (c *Client) RefreshToken(ctx context.Context) error {
	var resp LoginResponse
	httpResp, err := c.httpClient.R().
		SetContext(ctx).
		SetBody(map[string]string{"refresh_token": c.creds.RefreshToken}).
		SetResult(&resp).
		Post("/api/v1/auth/refresh")
	if err != nil {
		return fmt.Errorf("refresh token request: %w", err)
	}

	if httpResp.IsError() {
		return fmt.Errorf("refresh token failed: %s", httpErrorMessage(httpResp))
	}

	c.creds.AccessToken = resp.AccessToken
	c.creds.RefreshToken = resp.RefreshToken

	// Update the auth token in the resty client
	c.httpClient.SetAuthToken(resp.AccessToken)

	// Record the new expiry so subsequent calls can avoid unnecessary refreshes.
	if exp, err := jwtExpiry(resp.AccessToken); err == nil {
		c.creds.AccessTokenExpiry = exp
	} else {
		c.creds.AccessTokenExpiry = time.Time{} // zero = unknown
	}

	return config.Save(c.creds)
}

// WithTokenRefresh runs call and, if it fails with 401 Unauthorized, refreshes the access
// token once and retries. If the refresh fails, the original error is returned.
func (c *Client) WithTokenRefresh(ctx context.Context, call func() error) error {
	err := call()

	var httpErr *HTTPError
	if errors.As(err, &httpErr) && httpErr.StatusCode == http.StatusUnauthorized {
		if refreshErr := c.RefreshToken(ctx); refreshErr != nil {
			return err
		}

		return call()
	}

	return err
}

// ServiceTokenResponse is the response of POST /api/v1/auth/service-token.
type ServiceTokenResponse struct {
	Token     string `json:"token"`
	ExpiresAt string `json:"expires_at"`
}

// ServiceToken calls POST /api/v1/auth/service-token and returns a short-lived token for one service.
func (c *Client) ServiceToken(ctx context.Context, service string) (ServiceTokenResponse, error) {
	var resp ServiceTokenResponse
	httpResp, err := c.httpClient.R().
		SetContext(ctx).
		SetBody(map[string]string{"service": service}).
		SetResult(&resp).
		Post("/api/v1/auth/service-token")
	if err != nil {
		return ServiceTokenResponse{}, fmt.Errorf("service token request: %w", err)
	}

	if httpResp.IsError() {
		return ServiceTokenResponse{}, fmt.Errorf("service token failed: %s", httpErrorMessage(httpResp))
	}

	return resp, nil
}

// Me calls GET /api/v1/auth/me and returns the current user info.
func (c *Client) Me(ctx context.Context) (UserInfo, error) {
	var info UserInfo
	httpResp, err := c.httpClient.R().
		SetContext(ctx).
		SetResult(&info).
		Get("/api/v1/auth/me")
	if err != nil {
		return UserInfo{}, fmt.Errorf("get user info request: %w", err)
	}

	if httpResp.IsError() {
		return UserInfo{}, fmt.Errorf("get user info failed: server returned HTTP %d: %s", httpResp.StatusCode(), httpResp.String())
	}

	return info, nil
}

// Logout calls POST /api/v1/auth/logout to invalidate the access token on the server,
// then removes the local credentials file.
func (c *Client) Logout(ctx context.Context) error {
	// Best-effort server-side logout; ignore errors (token may already be expired).
	_, _ = c.httpClient.R().
		SetContext(ctx).
		SetHeader("X-Refresh-Token", c.creds.RefreshToken).
		Post("/api/v1/auth/logout")

	return config.Delete()
}

// AccessToken returns the current access token held by the client.
func (c *Client) AccessToken() string {
	return c.creds.AccessToken
}

// ServerURL returns the server URL the client is connected to.
func (c *Client) ServerURL() string {
	return c.serverURL
}

// HTTPClient returns the underlying resty client for making custom requests.
func (c *Client) HTTPClient() *resty.Client {
	return c.httpClient
}

// ---------------------------------------------------------------------------
// JWT helpers
// ---------------------------------------------------------------------------

// jwtExpiry decodes the payload of a JWT (without verifying the signature) and
// returns the value of the "exp" claim as a time.Time.
// It is used purely to decide whether a proactive token refresh is needed.
func jwtExpiry(token string) (time.Time, error) {
	const jwtPartCount = 3
	parts := strings.Split(token, ".")
	if len(parts) != jwtPartCount {
		return time.Time{}, fmt.Errorf("malformed JWT: expected %d parts, got %d", jwtPartCount, len(parts))
	}

	// JWT uses raw (unpadded) base64url encoding for the payload.
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return time.Time{}, fmt.Errorf("decode JWT payload: %w", err)
	}

	var claims struct {
		Exp int64 `json:"exp"`
	}
	if err := json.Unmarshal(payload, &claims); err != nil {
		return time.Time{}, fmt.Errorf("parse JWT claims: %w", err)
	}

	if claims.Exp == 0 {
		return time.Time{}, fmt.Errorf("JWT has no exp claim")
	}

	return time.Unix(claims.Exp, 0), nil
}

// Made with Bob

// ServiceTokenForLoggedInUser returns a short-lived token for one service, issued to the user
// who ran `catalog login`. The CLI uses it to call a service API directly (for example the
// digitize export and import used by `application backup` and `restore`).
func ServiceTokenForLoggedInUser(ctx context.Context, service string) (string, error) {
	c, err := New(ctx)
	if err != nil {
		return "", fmt.Errorf("a catalog login is required to call the %s API (run `ai-services catalog login`): %w", service, err)
	}

	resp, err := c.ServiceToken(ctx, service)
	if err != nil {
		return "", fmt.Errorf("get %s token: %w", service, err)
	}

	return resp.Token, nil
}
