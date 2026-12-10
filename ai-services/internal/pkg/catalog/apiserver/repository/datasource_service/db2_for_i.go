package datasourceservice

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"net/http"
	"reflect"
	"strings"
	"sync"

	mapepire "github.com/Mapepire-IBMi/mapepire-go"
	"github.com/gorilla/websocket"
	apimodels "github.com/project-ai-services/ai-services/internal/pkg/catalog/apiserver/models"
	"github.com/project-ai-services/ai-services/internal/pkg/logger"
)

const (
	// db2ForIDefaultPort is the default Mapepire daemon port.
	db2ForIDefaultPort = "8076"
	// db2ForIJobID is the identifier of the short-lived Mapepire SQL job used for the test.
	db2ForIJobID = "db2-for-i-test"
	// db2ForIAccessQuery is a read-only probe that returns the configured schema (library)
	// when it exists and the authenticated user is authorized to see it.
	db2ForIAccessQuery = "SELECT SCHEMA_NAME FROM QSYS2.SYSSCHEMAS WHERE SCHEMA_NAME = ?"
	// db2ForITablesQuery lists table names in a specified schema on IBM i.
	db2ForITablesQuery = `SELECT TABLE_NAME FROM QSYS2.SYSTABLES WHERE TABLE_SCHEMA = ? ORDER BY TABLE_NAME ASC`
	// db2ForIColumnsQuery lists non-binary column names for a specific table in a schema on IBM i.
	db2ForIColumnsQuery = `SELECT COLUMN_NAME FROM QSYS2.SYSCOLUMNS WHERE TABLE_SCHEMA = ? AND TABLE_NAME = ? AND DATA_TYPE NOT IN ('BINARY', 'VARBINARY', 'VARBIN', 'BLOB') ORDER BY ORDINAL_POSITION ASC`
	// typeTables is the discriminator for table listing.
	typeTables = "tables"
	// typeColumns is the discriminator for column listing.
	typeColumns = "columns"
	// errMsgDataQueryTimeout is returned when a datasource data query exceeds its time limit.
	errMsgDataQueryTimeout = "Datasource query timed out"
	// errMsgDb2ForITypeInvalid is returned when the requested data type is not supported by Db2 for i.
	errMsgDb2ForITypeInvalid = "Invalid type %q: supported types for 'db2_for_i' are [tables, columns]"
)

// mapepireDialerMu synchronizes custom TLS configuration changes applied to websocket.DefaultDialer.
var mapepireDialerMu sync.Mutex

// db2ForITester implements ConnectionTester for IBM Db2 for i accessed through Mapepire.
type db2ForITester struct{}

// NewDb2ForITester returns a ConnectionTester for IBM Db2 for i providers.
func NewDb2ForITester() ConnectionTester {
	return &db2ForITester{}
}

// TestConnection runs three sequential checks against a Mapepire daemon:
//  1. Network — TCP dial to host:port (port defaults to 8076 when not supplied) followed by a
//     TLS handshake that verifies the server certificate (using the optional certificate
//     or insecure setting if provided).
//  2. Auth    — Mapepire WebSocket handshake and IBM i authentication.
//  3. Access  — read-only query confirming the configured schema is accessible to the user.
//
// Certificate verification is performed unless allow_insecure_connection is enabled.
func (t *db2ForITester) TestConnection(ctx context.Context, params map[string]any) error {
	job, schema, err := openDb2ForIConnection(ctx, params)
	if err != nil {
		return err
	}
	defer func() { _ = job.Close() }()

	return checkDb2ForIAccess(ctx, job, schema)
}

// openDb2ForIConnection sets up TLS, verifies network reachability, and establishes
// an authenticated SQL job with the Mapepire daemon using connection parameters.
// Returns the connected *mapepire.SQLJob, the configured schema name, or an error.
func openDb2ForIConnection(ctx context.Context, params map[string]any) (*mapepire.SQLJob, string, error) {
	host, _ := params["host"].(string)
	schema, _ := params["schema"].(string)
	username, _ := params["username"].(string)
	password, _ := params["password"].(string)
	port := portFromParam(params["port"], db2ForIDefaultPort)
	certificate, _ := params["certificate"].(string)
	allowInsecure, _ := params["allow_insecure_connection"].(bool)

	tlsCfg, err := db2ForITLSConfig(host, certificate, allowInsecure)
	if err != nil {
		return nil, "", err
	}

	if err := checkDb2ForINetwork(ctx, host, port, tlsCfg); err != nil {
		return nil, "", err
	}

	job, err := connectDb2ForIJob(ctx, mapepire.DaemonServer{
		Host:               host,
		User:               username,
		Password:           password,
		Port:               port,
		IgnoreUnauthorized: allowInsecure,
	}, username, tlsCfg)
	if err != nil {
		return nil, "", err
	}

	return job, schema, nil
}

// db2ForITLSConfig creates a *tls.Config with the given host, optional PEM certificate, and insecure setting.
func db2ForITLSConfig(host, certPEM string, allowInsecure bool) (*tls.Config, error) {
	tlsCfg := &tls.Config{
		ServerName:         host,
		MinVersion:         tls.VersionTLS12,
		InsecureSkipVerify: allowInsecure,
	}

	if certPEM != "" {
		pool, err := x509.SystemCertPool()
		if err != nil || pool == nil {
			pool = x509.NewCertPool()
		}
		if !pool.AppendCertsFromPEM([]byte(certPEM)) {
			return nil, &ConnectionCheckError{
				CheckType: ConnectionCheckAuth,
				Message:   "invalid certificate: failed to parse PEM certificate",
			}
		}
		if !allowInsecure {
			tlsCfg.RootCAs = pool
		}
	}

	return tlsCfg, nil
}

// checkDb2ForINetwork verifies TCP reachability of the Mapepire daemon and that its TLS
// certificate can be verified. The Mapepire SDK flattens connect errors into strings, so a
// certificate failure there is indistinguishable from a credential failure; checking it here
// keeps it classified as a network error.
func checkDb2ForINetwork(ctx context.Context, host, port string, tlsCfg *tls.Config) error {
	conn, dialErr := dialTCP(ctx, host, port, connectionTestTimeout)
	if dialErr != nil {
		return dialErr
	}
	// The Mapepire SDK opens its own WebSocket connection.
	defer func() { _ = conn.Close() }()

	return checkDb2ForITLS(ctx, conn, net.JoinHostPort(host, port), tlsCfg)
}

// checkDb2ForITLS performs a TLS handshake over an established TCP connection using the provided
// TLS configuration. Only certificate verification failures are reported; other handshake failures
// are left to the connect step.
func checkDb2ForITLS(ctx context.Context, conn net.Conn, addr string, tlsCfg *tls.Config) error {
	err := tls.Client(conn, tlsCfg).HandshakeContext(ctx)

	var certErr *tls.CertificateVerificationError
	if errors.As(err, &certErr) {
		return &ConnectionCheckError{
			CheckType: ConnectionCheckNetwork,
			Message:   fmt.Sprintf("TLS handshake with %s failed: %v", addr, err),
		}
	}

	return nil
}

// connectDb2ForIJob opens an authenticated Mapepire SQL job. Connect does not accept a
// context, so it is raced against the phase timeout. A job that connects after the timeout is
// closed by the cleanup callback.
func connectDb2ForIJob(ctx context.Context, creds mapepire.DaemonServer, username string, tlsCfg *tls.Config) (*mapepire.SQLJob, error) {
	job := mapepire.NewSQLJob(db2ForIJobID)

	_, err := runWithTimeout(ctx, connectionTestTimeout, func() (struct{}, error) {
		mapepireDialerMu.Lock()
		origTLS := websocket.DefaultDialer.TLSClientConfig
		if tlsCfg != nil && !creds.IgnoreUnauthorized {
			websocket.DefaultDialer.TLSClientConfig = tlsCfg
		}
		defer func() {
			websocket.DefaultDialer.TLSClientConfig = origTLS
			mapepireDialerMu.Unlock()
		}()

		return struct{}{}, job.Connect(creds)
	}, func(struct{}) { _ = job.Close() })
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
			return nil, &ConnectionCheckError{
				CheckType: ConnectionCheckNetwork,
				Message:   fmt.Sprintf("Mapepire connection timed out after %v", connectionTestTimeout),
			}
		}

		return nil, &ConnectionCheckError{
			CheckType: ConnectionCheckAuth,
			Message:   fmt.Sprintf("Database authentication failed for user %s: check username and password", username),
		}
	}

	return job, nil
}

// checkDb2ForIAccess confirms the configured schema (library) exists and that the
// authenticated user is authorized to access it. IBM i object names are upper case, so the
// name is matched case-insensitively. QSYS2.SYSSCHEMAS only lists schemas the user may see.
func checkDb2ForIAccess(ctx context.Context, job *mapepire.SQLJob, schema string) error {
	name := strings.ToUpper(strings.TrimSpace(schema))

	res, err := runWithTimeout(ctx, connectionTestTimeout, func() (*mapepire.ServerResponse, error) {
		q, err := job.QueryWithOptions(db2ForIAccessQuery, mapepire.QueryOptions{
			Rows:       1,
			Parameters: [][]any{{name}},
		})
		if err != nil {
			return nil, err
		}

		return q.Execute()
	}, nil)
	if err == nil && (res == nil || !res.Success) {
		err = errors.New("query reported success = false")
	}
	if err != nil {
		return &ConnectionCheckError{
			CheckType: ConnectionCheckAccess,
			Message:   fmt.Sprintf("Database query test failed: %v", err),
		}
	}

	if len(res.Data) == 0 {
		return &ConnectionCheckError{
			CheckType: ConnectionCheckAccess,
			Message:   fmt.Sprintf("Schema %q is not accessible: it does not exist or the user is not authorized to access it", schema),
		}
	}

	return nil
}

// db2ForIDataProvider implements DatasourceDataProvider for IBM Db2 for i.
type db2ForIDataProvider struct{}

// NewDb2ForIDataProvider returns a new DatasourceDataProvider for IBM Db2 for i.
func NewDb2ForIDataProvider() DatasourceDataProvider {
	return &db2ForIDataProvider{}
}

// ValidateDataRequest performs provider-level validation for query parameters.
func (p *db2ForIDataProvider) ValidateDataRequest(_ context.Context, req apimodels.DatasourceDataRequest) error {
	typeParam := strings.TrimSpace(req.Type)
	if typeParam == "" {
		return &ValidationError{
			Code:    http.StatusBadRequest,
			Message: "Query parameter 'type' is required",
		}
	}

	if typeParam != typeTables && typeParam != typeColumns {
		return &ValidationError{
			Code:    http.StatusBadRequest,
			Message: fmt.Sprintf(errMsgDb2ForITypeInvalid, typeParam),
		}
	}

	if typeParam == typeColumns {
		tableParam := strings.TrimSpace(req.Table)
		if tableParam == "" {
			return &ValidationError{
				Code:    http.StatusBadRequest,
				Message: "Parameter 'table' is required when type is 'columns'",
			}
		}
	}

	return nil
}

// FetchData executes the data query against Db2 for i using Mapepire.
func (p *db2ForIDataProvider) FetchData(ctx context.Context, params map[string]any, req apimodels.DatasourceDataRequest) (*DataResult, error) {
	if ctx.Err() != nil {
		return nil, &ValidationError{
			Code:    http.StatusGatewayTimeout,
			Message: errMsgDataQueryTimeout,
		}
	}

	job, schemaParam, err := openDb2ForIConnection(ctx, params)
	if err != nil {
		logger.ErrorfCtx(ctx, "failed to connect to IBM Db2 for i: %v", err)

		return nil, &ValidationError{
			Code:    http.StatusUnprocessableEntity,
			Message: "Failed to connect to IBM Db2 for i",
		}
	}
	defer func() { _ = job.Close() }()

	schema := strings.ToUpper(strings.TrimSpace(schemaParam))

	dataType := strings.TrimSpace(req.Type)
	switch dataType {
	case typeTables:
		return fetchDb2ForITables(ctx, job, schema)
	case typeColumns:
		return fetchDb2ForIColumns(ctx, job, schema, req.Table)
	default:
		return nil, &ValidationError{
			Code:    http.StatusBadRequest,
			Message: fmt.Sprintf(errMsgDb2ForITypeInvalid, dataType),
		}
	}
}

// getColumnDataValue extracts the decoded value held by mapepire.ColumnData. The SDK stores it in
// an unexported embedded field, so it is read through reflection, which allows reading (not
// modifying) unexported fields of basic kinds.
func getColumnDataValue(col mapepire.ColumnData) any {
	field := reflect.ValueOf(col).Field(0)
	if field.IsNil() {
		return nil
	}

	value := field.Elem()

	switch value.Kind() {
	case reflect.String:
		return value.String()
	case reflect.Float64:
		return value.Float()
	case reflect.Bool:
		return value.Bool()
	default:
		return fmt.Sprint(value)
	}
}

// convertMapepireRows converts mapepire.ColumnData row maps into standard map[string]any rows.
func convertMapepireRows(rawRows []map[string]mapepire.ColumnData) []map[string]any {
	rows := make([]map[string]any, 0, len(rawRows))
	for _, row := range rawRows {
		converted := make(map[string]any, len(row))
		for k, v := range row {
			converted[k] = getColumnDataValue(v)
		}
		rows = append(rows, converted)
	}

	return rows
}

// runDb2ForIQueryAllPages executes the query and fetches every page of results.
func runDb2ForIQueryAllPages(job *mapepire.SQLJob, query string, params [][]any) (*mapepire.ServerResponse, error) {
	q, err := job.QueryWithOptions(query, mapepire.QueryOptions{
		Rows:       mapepire.MAX_FETCH_SIZE,
		Parameters: params,
	})
	if err != nil {
		return nil, err
	}

	res, err := q.Execute()
	if err != nil {
		return nil, err
	}

	for res != nil && res.Success && !res.IsDone {
		more, err := q.FetchMore(q.ID, mapepire.MAX_FETCH_SIZE)
		if err != nil {
			return nil, err
		}
		if more == nil || !more.Success {
			return more, nil
		}
		res.Data = append(res.Data, more.Data...)
		res.IsDone = more.IsDone
	}

	return res, nil
}

// executeDb2ForIQuery runs a query on the Mapepire SQL job and returns row maps or a ValidationError.
func executeDb2ForIQuery(ctx context.Context, job *mapepire.SQLJob, query string, params [][]any) ([]map[string]any, error) {
	res, err := runWithTimeout(ctx, connectionTestTimeout, func() (*mapepire.ServerResponse, error) {
		return runDb2ForIQueryAllPages(job, query, params)
	}, nil)
	if err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) || errors.Is(err, context.DeadlineExceeded) || strings.Contains(err.Error(), "timed out") {
			return nil, &ValidationError{
				Code:    http.StatusGatewayTimeout,
				Message: errMsgDataQueryTimeout,
			}
		}

		logger.ErrorfCtx(ctx, "Db2 for i query failed: %v", err)

		return nil, &ValidationError{
			Code:    http.StatusUnprocessableEntity,
			Message: "Database query failed",
		}
	}
	if res == nil || !res.Success {
		logger.ErrorfCtx(ctx, "Db2 for i query reported success = false")

		return nil, &ValidationError{
			Code:    http.StatusUnprocessableEntity,
			Message: "Database query reported failure",
		}
	}

	return convertMapepireRows(res.Data), nil
}

// fetchDb2ForITables executes table listing query on IBM i Db2.
func fetchDb2ForITables(ctx context.Context, job *mapepire.SQLJob, schema string) (*DataResult, error) {
	rows, err := executeDb2ForIQuery(ctx, job, db2ForITablesQuery, [][]any{{schema}})
	if err != nil {
		return nil, err
	}

	tables := make([]string, 0, len(rows))
	for _, row := range rows {
		name := extractString(row, "TABLE_NAME")
		if name != "" {
			tables = append(tables, name)
		}
	}

	return &DataResult{
		Metadata: map[string]any{
			"schema": schema,
			"total":  len(tables),
		},
		Data: tables,
	}, nil
}

// fetchDb2ForIColumns executes column listing query on IBM i Db2.
func fetchDb2ForIColumns(ctx context.Context, job *mapepire.SQLJob, schema, table string) (*DataResult, error) {
	upperTable := strings.ToUpper(strings.TrimSpace(table))

	rows, err := executeDb2ForIQuery(ctx, job, db2ForIColumnsQuery, [][]any{{schema, upperTable}})
	if err != nil {
		return nil, err
	}

	columns := make([]string, 0, len(rows))
	for _, row := range rows {
		name := extractString(row, "COLUMN_NAME")
		if name != "" {
			columns = append(columns, name)
		}
	}

	if len(columns) == 0 {
		return nil, &ValidationError{
			Code:    http.StatusNotFound,
			Message: fmt.Sprintf("Table %q not found in schema %q", table, schema),
		}
	}

	return &DataResult{
		Metadata: map[string]any{
			"table":  upperTable,
			"schema": schema,
			"total":  len(columns),
		},
		Data: columns,
	}, nil
}

// extractString extracts a string value from a row map using case-insensitive key lookup.
func extractString(row map[string]any, keys ...string) string {
	for _, key := range keys {
		for k, v := range row {
			if strings.EqualFold(k, key) {
				if str, ok := v.(string); ok {
					return strings.TrimSpace(str)
				}
				if v != nil {
					return strings.TrimSpace(fmt.Sprintf("%v", v))
				}
			}
		}
	}

	return ""
}
