import { useEffect, useState } from "react";
import { InlineNotification } from "@carbon/react";
import { subscribeLoginError } from "@/services/auth";
import styles from "./LoginError.module.scss";

// Shows why signing in with the catalog could not start (for example an unconfigured catalog UI
// URL). Without it the page would stay blank, because the sign-in runs from request interceptors.
const LoginError = () => {
  const [message, setMessage] = useState<string | null>(null);

  useEffect(() => subscribeLoginError(setMessage), []);

  if (!message) {
    return null;
  }

  return (
    <div className={styles.container}>
      <InlineNotification
        kind="error"
        role="alert"
        title="Sign-in failed"
        subtitle={message}
        lowContrast
        onCloseButtonClick={() => setMessage(null)}
      />
    </div>
  );
};

export default LoginError;
