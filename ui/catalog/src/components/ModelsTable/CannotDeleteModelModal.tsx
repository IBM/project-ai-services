import {
  Modal,
  InlineNotification,
  SkeletonText,
  UnorderedList,
  ListItem,
} from "@carbon/react";
import type { ModelApplication } from "@/types/api.types";
import styles from "./CannotDeleteModelModal.module.scss";

export interface CannotDeleteModelModalProps {
  isOpen: boolean;
  // True while the connected services are being fetched; shows a skeleton body
  isLoading?: boolean;
  // Services currently using the model, fetched fresh when delete was requested
  applications: ModelApplication[];
  // Set when the services could not be loaded; shown inline in place of the list
  loadError?: string | null;
  onClose: () => void;
}

const CannotDeleteModelModal = ({
  isOpen,
  isLoading = false,
  applications,
  loadError = null,
  onClose,
}: CannotDeleteModelModalProps) => {
  const isMultiple = applications.length > 1;

  return (
    <Modal
      open={isOpen}
      size="sm"
      passiveModal
      modalHeading="Cannot delete model"
      onRequestClose={onClose}
    >
      <div
        className={styles.modalBody}
        aria-busy={isLoading}
        aria-live="polite"
      >
        {isLoading ? (
          <SkeletonText paragraph lineCount={3} />
        ) : (
          <>
            {loadError ? (
              <>
                <p className={styles.description}>
                  This model is in use by one or more services. Delete them and
                  then try again.
                </p>
                <InlineNotification
                  kind="error"
                  lowContrast
                  hideCloseButton
                  title="Failed to load the services"
                  subtitle={loadError}
                  className={styles.errorNotification}
                />
              </>
            ) : (
              <>
                <p className={styles.description}>
                  {isMultiple
                    ? "This model is in use by the following services. Delete them and then try again."
                    : "This model is in use by the following service. Delete the service and then try again."}
                </p>

                <UnorderedList className={styles.servicesList}>
                  {applications.map((app) => (
                    <ListItem key={app.id}>{app.name}</ListItem>
                  ))}
                </UnorderedList>
              </>
            )}
          </>
        )}
      </div>
    </Modal>
  );
};

export default CannotDeleteModelModal;
