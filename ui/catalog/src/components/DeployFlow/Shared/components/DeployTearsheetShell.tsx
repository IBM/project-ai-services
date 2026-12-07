import { Tearsheet } from "@carbon/ibm-products";
import {
  ProgressIndicator,
  ProgressStep,
  ActionableNotification,
  InlineNotification,
  SkeletonText,
  TextInputSkeleton,
} from "@carbon/react";
import styles from "../DeployFlow.shared.module.scss";

export interface StepDefinition {
  label: string;
  description?: string;
  complete?: boolean;
}

interface DeployTearsheetShellProps {
  open: boolean;
  onClose: () => void;
  title: string;
  steps: StepDefinition[];
  currentStep: number;
  isLastStep: boolean;
  isDeploying: boolean;
  isPrimaryDisabled: boolean;
  // Disables Back, e.g. while an unsaved draft would be lost
  isBackDisabled?: boolean;
  onBack: () => void;
  onNext: () => void;
  onSubmit: () => void;
  deployError: string | null;
  deployToastOpen: boolean;
  onRetryDeploy: () => void;
  onDismissToast: () => void;
  isLoading?: boolean;
  error?: string | null;
  submitLabel?: string;
  submittingLabel?: string;
  errorTitle?: string;
  children: React.ReactNode;
}

export const DeployTearsheetShell = ({
  open,
  onClose,
  title,
  steps,
  currentStep,
  isLastStep,
  isDeploying,
  isPrimaryDisabled,
  isBackDisabled = false,
  onBack,
  onNext,
  onSubmit,
  deployError,
  deployToastOpen,
  onRetryDeploy,
  onDismissToast,
  isLoading = false,
  error = null,
  submitLabel = "Deploy",
  submittingLabel = "Deploying...",
  errorTitle = "Deployment failed",
  children,
}: DeployTearsheetShellProps) => {
  const handleSubmitWithDismiss = () => {
    if (deployToastOpen) {
      onDismissToast();
    }
    onSubmit();
  };

  const actions = [
    {
      label: "Cancel",
      kind: "ghost" as const,
      onClick: onClose,
      disabled: isDeploying,
    },
    {
      label: "Back",
      kind: "secondary" as const,
      onClick: onBack,
      disabled: currentStep === 0 || isDeploying || isBackDisabled,
    },
    {
      label: isLastStep
        ? isDeploying
          ? submittingLabel
          : submitLabel
        : "Next",
      kind: "primary" as const,
      onClick: isLastStep ? handleSubmitWithDismiss : onNext,
      disabled: isPrimaryDisabled || isDeploying,
    },
  ];

  return (
    <>
      {deployToastOpen && deployError && (
        <ActionableNotification
          actionButtonLabel="Try again"
          aria-label="close notification"
          kind="error"
          role="alert"
          closeOnEscape
          title={errorTitle}
          subtitle={deployError}
          onCloseButtonClick={onDismissToast}
          onActionButtonClick={() => {
            if (!isDeploying) {
              onDismissToast();
              onRetryDeploy();
            }
          }}
          className={styles.deployErrorNotification}
        />
      )}
      <Tearsheet
        open={open}
        onClose={onClose}
        title={title}
        actions={actions}
        className="customTearsheet"
        influencer={
          <div className={styles.influencerContent}>
            <ProgressIndicator currentIndex={currentStep} vertical>
              {steps.map((step) => (
                <ProgressStep
                  key={step.label}
                  label={step.label}
                  description={step.description}
                  complete={step.complete}
                />
              ))}
            </ProgressIndicator>
          </div>
        }
        influencerPosition="left"
        influencerWidth="narrow"
      >
        <div className={styles.stepContent}>
          {isLoading ? (
            <div className={styles.skeletonContent}>
              <SkeletonText width="40%" className={styles.skeletonHeading} />
              <TextInputSkeleton />
              <TextInputSkeleton />
              <SkeletonText lineCount={2} width="80%" />
            </div>
          ) : error ? (
            <InlineNotification
              kind="error"
              title="Failed to load deploy options."
              subtitle="Cancel and reopen to try again."
              lowContrast
              hideCloseButton
            />
          ) : (
            children
          )}
        </div>
      </Tearsheet>
    </>
  );
};
