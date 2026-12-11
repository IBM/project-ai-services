import {
  Button,
  ButtonSkeleton,
  Column,
  Grid,
  InlineNotification,
  SkeletonText,
  Tag,
  TextInput,
  TextInputSkeleton,
} from "@carbon/react";
import { ProductiveCard } from "@carbon/ibm-products";
import { Badge } from "@carbon/icons-react";
import { AllocatedResources, DetailsLayout, StatusTag } from "@/components";
import { PROVIDER_DEPLOYMENT_TYPES, WORKER_RUNTIME_LABELS } from "@/constants";
import { useModelDetails } from "@/hooks/useModelDetails";
import { useGenerateModelKey } from "@/hooks/useGenerateModelKey";
import { useResourceConsumption } from "@/hooks/useResourceConsumption";
import GenerateKeyModal from "./GenerateKeyModal";
import styles from "./ModelDetails.module.scss";

// Shown when a value is absent (e.g. no worker or profile for remote models)
const PLACEHOLDER = "—";

export interface ModelDetailsProps {
  modelId: string;
  modelName: string;
  onBack: () => void;
}

interface DetailRowProps {
  label: string;
  value: string | number;
}

// A label/value pair in a details card
const DetailRow = ({ label, value }: DetailRowProps) => (
  <div className={styles.detailRow}>
    <span className={styles.detailLabel}>{label}</span>
    <span className={styles.detailValue}>{value}</span>
  </div>
);

// Detail screen for a single model deployment
const ModelDetails = ({ modelId, modelName, onBack }: ModelDetailsProps) => {
  const { detail, certifiedBy, isLoading, error } = useModelDetails(modelId);
  const keyGen = useGenerateModelKey(modelId);
  const {
    resources,
    acceleratorCards,
    error: resourcesError,
    isLoading: isLoadingResources,
  } = useResourceConsumption("model", modelId);

  const runtimeType = detail?.worker?.runtime_type;
  // Remote models have no worker
  const deploymentType =
    detail?.deployment_type === PROVIDER_DEPLOYMENT_TYPES.REMOTE
      ? "Remote"
      : runtimeType
        ? (WORKER_RUNTIME_LABELS[runtimeType.toLowerCase()]?.label ??
          runtimeType)
        : PLACEHOLDER;
  const modelEndpoint = detail?.endpoints?.[0]?.url;
  // Null for remote models
  const resourceProfile = detail?.profile
    ? `${detail.profile.name} (${detail.profile.description})`
    : PLACEHOLDER;

  const renderContent = () => {
    if (error) {
      return (
        <InlineNotification
          kind="error"
          role="alert"
          title="Failed to load model details:"
          subtitle={error}
          lowContrast
          hideCloseButton
        />
      );
    }

    if (isLoading || !detail) {
      return (
        <Grid className={styles.cardsGrid}>
          <Column sm={4} md={8} lg={16}>
            <AllocatedResources
              resources={resources}
              acceleratorCards={acceleratorCards}
              isLoading={isLoadingResources}
              error={resourcesError}
            />
          </Column>

          <Column sm={4} md={8} lg={16}>
            <ProductiveCard title="Details" className={styles.card}>
              <div role="status">
                <span className="cds--visually-hidden">
                  Loading model details
                </span>
                <div className={styles.deploymentName}>
                  <TextInputSkeleton />
                </div>
                <SkeletonText paragraph lineCount={6} />
              </div>
            </ProductiveCard>
          </Column>

          <Column sm={4} md={8} lg={16}>
            <ProductiveCard
              title="Integration endpoints"
              className={styles.card}
            >
              <div className={styles.endpointBlock}>
                <SkeletonText lineCount={1} width="40%" />
                <ButtonSkeleton size="md" />
              </div>
            </ProductiveCard>
          </Column>

          <Column sm={4} md={8} lg={16}>
            <ProductiveCard title="Services" className={styles.card}>
              <SkeletonText paragraph lineCount={2} />
            </ProductiveCard>
          </Column>
        </Grid>
      );
    }

    return (
      <Grid className={styles.cardsGrid}>
        <Column sm={4} md={8} lg={16}>
          <AllocatedResources
            resources={resources}
            acceleratorCards={acceleratorCards}
            isLoading={isLoadingResources}
            error={resourcesError}
          />
        </Column>

        <Column sm={4} md={8} lg={16}>
          <ProductiveCard title="Details" className={styles.card}>
            <div className={styles.deploymentName}>
              <TextInput
                id="model-deployment-name"
                labelText="Deployment name"
                value={detail.name}
                readOnly
              />
            </div>
            <div className={styles.detailRows}>
              <DetailRow
                label="Type"
                value={detail.component_type.name || detail.component_type.id}
              />
              <DetailRow
                label="Worker resource"
                value={detail.worker?.name ?? PLACEHOLDER}
              />
              <DetailRow label="Deployment type" value={deploymentType} />
              <DetailRow label="Resource profile" value={resourceProfile} />
              <DetailRow
                label="Inference backend"
                value={detail.provider.name}
              />
              <DetailRow
                label="Services using this model-backend"
                value={detail.connected_services}
              />
            </div>
          </ProductiveCard>
        </Column>

        <Column sm={4} md={8} lg={16}>
          <ProductiveCard title="Integration endpoints" className={styles.card}>
            <div className={styles.endpointBlock}>
              <div className={styles.detailRow}>
                <span className={styles.detailLabel}>Model endpoint</span>
                <span className={styles.detailValue}>
                  {modelEndpoint ? (
                    <a
                      href={modelEndpoint}
                      target="_blank"
                      rel="noopener noreferrer"
                      className={styles.link}
                    >
                      {modelEndpoint}
                    </a>
                  ) : (
                    PLACEHOLDER
                  )}
                </span>
              </div>
              <div>
                <Button
                  kind="tertiary"
                  size="md"
                  onClick={keyGen.open}
                  disabled={keyGen.isGenerating}
                >
                  Generate API key
                </Button>
              </div>
            </div>
          </ProductiveCard>
        </Column>

        <Column sm={4} md={8} lg={16}>
          <ProductiveCard title="Services" className={styles.card}>
            <div className={styles.detailRows}>
              {(detail.applications ?? []).length === 0 ? (
                <span className={styles.detailValue}>
                  No services are using this model.
                </span>
              ) : (
                <>
                  <div className={`${styles.detailRow} ${styles.headerRow}`}>
                    <span className={styles.detailLabel}>Name</span>
                    <span className={styles.detailValue}>Type</span>
                  </div>
                  {(detail.applications ?? []).map((application) => (
                    <DetailRow
                      key={application.id}
                      label={application.name}
                      value={application.type}
                    />
                  ))}
                </>
              )}
            </div>
          </ProductiveCard>
        </Column>
      </Grid>
    );
  };

  const title = detail?.name ?? modelName;

  return (
    <>
      <DetailsLayout
        backLabel="Models"
        onBack={onBack}
        title={title}
        titleAsText={title}
        subtitle={
          detail && (
            <>
              <StatusTag status={detail.status} />
              <Tag type="gray">{detail.model}</Tag>
              {certifiedBy && (
                <span className={styles.certifiedBadge}>
                  <Badge size={16} className={styles.badgeIcon} />
                  <span className={styles.badgeName}>{certifiedBy}</span>
                </span>
              )}
            </>
          )
        }
        navItems={[{ key: "details", label: "Details" }]}
        activeKey="details"
      >
        {renderContent()}
      </DetailsLayout>

      <GenerateKeyModal
        isOpen={keyGen.isOpen}
        isGenerating={keyGen.isGenerating}
        apiKey={keyGen.apiKey}
        error={keyGen.error}
        onConfirm={keyGen.generate}
        onRetry={keyGen.generate}
        onClose={keyGen.close}
      />
    </>
  );
};

export default ModelDetails;
