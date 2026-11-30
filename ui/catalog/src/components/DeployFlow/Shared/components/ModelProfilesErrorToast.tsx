import { useState } from "react";
import { ToastNotification } from "@carbon/react";
import styles from "./ModelProfilesErrorToast.module.scss";

/** Top-right error toast shown when the model profiles could not be loaded. */
export const ModelProfilesErrorToast = () => {
  const [dismissed, setDismissed] = useState(false);

  if (dismissed) return null;

  return (
    <ToastNotification
      kind="error"
      aria-label="close notification"
      title="Could not load model profiles"
      subtitle="Showing default resources, so the numbers may be inaccurate."
      onCloseButtonClick={() => setDismissed(true)}
      className={styles.toast}
    />
  );
};
