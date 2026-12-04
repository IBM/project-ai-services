import {
  Button,
  InlineNotification,
  TextInput,
  Theme,
  Grid,
  Column,
  ToastNotification,
} from "@carbon/react";
import { ArrowRight } from "@carbon/icons-react";
import { useState, useEffect } from "react";
import { useNavigate, useLocation } from "react-router";
import styles from "./Login.module.scss";
import { login } from "@/api/auth";
import { ROUTES, APP_NAME } from "@/constants";
import {
  LogoutReason,
  SESSION_STORAGE_KEYS,
  type LoginLocationState,
} from "@/types/navigation.types";
import axios, { type AxiosError } from "axios";

function safeRoute(route: string | null): string {
  return route && /^\/(?!\/)/.test(route) && route !== ROUTES.LOGIN
    ? route
    : ROUTES.DIGITAL_ASSISTANTS;
}

const LoginPage = () => {
  const navigate = useNavigate();
  const location = useLocation();

  const [username, setUsername] = useState<string>("");
  const [password, setPassword] = useState<string>("");

  const [credentialError, setCredentialError] = useState<boolean>(false);
  const [networkError, setNetworkError] = useState<boolean>(false);
  const [loading, setLoading] = useState<boolean>(false);
  // Mount-only by design: /login is always entered fresh (redirect or direct navigation), so we only need to read inactivity state once at mount.
  const [showInactivityNotification, setShowInactivityNotification] =
    useState<boolean>(() => {
      const locationState = location.state as LoginLocationState | null;
      return (
        locationState?.logoutReason === LogoutReason.INACTIVITY ||
        sessionStorage.getItem(SESSION_STORAGE_KEYS.LOGOUT_REASON) ===
          LogoutReason.INACTIVITY
      );
    });

  // navigate() is ignored during render in react-router 8.x, so clear sessionStorage and reset history state after mount.
  useEffect(() => {
    if (!showInactivityNotification) return;
    sessionStorage.removeItem(SESSION_STORAGE_KEYS.LOGOUT_REASON);
    sessionStorage.removeItem(SESSION_STORAGE_KEYS.LOGOUT_MESSAGE);
    if (location.state)
      navigate(location.pathname, { replace: true, state: null });
  }, []); // eslint-disable-line react-hooks/exhaustive-deps

  const handleLogin = async (): Promise<void> => {
    setCredentialError(false);
    setNetworkError(false);
    setLoading(true);

    try {
      await login({
        username,
        password,
      });

      const searchParams = new URLSearchParams(location.search);
      const returnTo = safeRoute(searchParams.get("return_to"));
      navigate(returnTo);
    } catch (error) {
      const axiosError = axios.isAxiosError(error)
        ? error
        : axios.isAxiosError((error as { cause?: unknown })?.cause)
          ? (error as { cause: AxiosError }).cause
          : null;

      if (axiosError?.response) {
        if (
          axiosError.response.status === 400 ||
          axiosError.response.status === 401
        ) {
          setCredentialError(true);
        } else {
          setNetworkError(true);
        }
      } else {
        setNetworkError(true);
      }
    } finally {
      setLoading(false);
    }
  };

  return (
    <Theme theme="white">
      {networkError && (
        <ToastNotification
          kind="error"
          title="Network error"
          subtitle="Unable to connect to server. Please try again."
          timeout={5000}
          onClose={() => setNetworkError(false)}
          className={styles.toastNotification}
        />
      )}
      <Grid fullWidth className={styles.loginPage}>
        <Column lg={8} md={4} sm={4} className={styles.loginLeft}>
          <div className={styles.loginForm}>
            <h1 className={styles.heading}>
              Log in to <strong>{APP_NAME}</strong>
            </h1>

            <form
              className={styles.inputFields}
              onSubmit={(e) => {
                e.preventDefault();
                handleLogin();
              }}
            >
              {showInactivityNotification && (
                <InlineNotification
                  kind="warning"
                  role="alert"
                  title="Session expired"
                  subtitle="You were logged out due to inactivity."
                  lowContrast
                  hideCloseButton={false}
                  onCloseButtonClick={() =>
                    setShowInactivityNotification(false)
                  }
                />
              )}

              {credentialError && (
                <InlineNotification
                  kind="error"
                  role="alert"
                  title="Incorrect user ID or password."
                  lowContrast
                />
              )}

              <TextInput
                id="user-id"
                labelText="User ID"
                value={username}
                onChange={(e: React.ChangeEvent<HTMLInputElement>) =>
                  setUsername(e.target.value)
                }
                invalid={credentialError}
              />

              <TextInput
                id="password"
                labelText="Password"
                type="password"
                value={password}
                onChange={(e: React.ChangeEvent<HTMLInputElement>) =>
                  setPassword(e.target.value)
                }
                invalid={credentialError}
              />

              <Button
                type="submit"
                kind="primary"
                renderIcon={ArrowRight}
                className={styles.continueButton}
                disabled={loading}
              >
                {loading ? "Logging in..." : "Log in"}
              </Button>
            </form>
          </div>
        </Column>

        <Column lg={8} md={4} sm={0} className={styles.loginRight} />
      </Grid>
    </Theme>
  );
};

export default LoginPage;
