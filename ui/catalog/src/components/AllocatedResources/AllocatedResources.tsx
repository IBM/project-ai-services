import {
  InlineNotification,
  ProgressBar,
  SkeletonPlaceholder,
  SkeletonText,
} from "@carbon/react";
import { ProductiveCard } from "@carbon/ibm-products";
import type { AcceleratorCards, ResourceAllocation } from "@/types/api.types";
import { calculatePercentage } from "@/utils/resourceConsumption";
import styles from "./AllocatedResources.module.scss";

export interface AllocatedResourcesProps {
  resources: ResourceAllocation[];
  acceleratorCards: AcceleratorCards[];
  isLoading: boolean;
  error?: string | null;
}

// Picks the progress bar colour class from how full the resource is
const getProgressClass = (percentage: number) => {
  if (percentage > 90) return styles.progressDanger;
  if (percentage > 80) return styles.progressWarning;
  return styles.progressSuccess;
};

// Card showing processor and memory usage bars and the allocated accelerator cards
const AllocatedResources = ({
  resources,
  acceleratorCards,
  isLoading,
  error,
}: AllocatedResourcesProps) => {
  const midpoint = Math.ceil(acceleratorCards.length / 2);
  const leftCards = acceleratorCards.slice(0, midpoint);
  const rightCards = acceleratorCards.slice(midpoint);

  const renderResources = () => {
    if (isLoading) {
      return (
        <div className={styles.resourcesRow} role="status">
          <span className="cds--visually-hidden">Loading resources</span>
          {[0, 1].map((index) => (
            <div key={index} className={styles.resourceItem}>
              <SkeletonText lineCount={1} width="30%" />
              <SkeletonPlaceholder className={styles.resourceSkeletonBar} />
              <div className={styles.resourceStats}>
                <SkeletonText lineCount={1} width="35%" />
                <SkeletonText lineCount={1} width="40%" />
              </div>
            </div>
          ))}
        </div>
      );
    }

    if (error) {
      return (
        <InlineNotification
          kind="error"
          role="alert"
          title="Failed to load resources:"
          subtitle={error}
          lowContrast
          hideCloseButton
        />
      );
    }

    return (
      <div className={styles.resourcesRow}>
        {resources.map((resource) => {
          const percentage = calculatePercentage(
            resource.used,
            resource.allocated,
          );

          return (
            <div key={resource.name} className={styles.resourceItem}>
              <h4 className={styles.resourceName}>{resource.name}</h4>
              <ProgressBar
                value={percentage}
                max={100}
                label={resource.name}
                helperText=""
                hideLabel
                className={getProgressClass(percentage)}
              />
              <div className={styles.resourceStats}>
                <span className={styles.statValue}>
                  {resource.used} {`(${percentage}%)`} used
                </span>
                <span className={styles.statValue}>
                  {resource.allocated} {resource.unit} allocated
                </span>
              </div>
            </div>
          );
        })}
      </div>
    );
  };

  return (
    <ProductiveCard title="Allocated resources" className={styles.resourceCard}>
      {renderResources()}

      {!isLoading && !error && acceleratorCards.length > 0 && (
        <div className={styles.acceleratorCards}>
          <h4 className={styles.acceleratorCardsTitle}>Accelerator cards</h4>
          <div className={styles.acceleratorCardsColumns}>
            <ol className={styles.acceleratorCardsList}>
              {leftCards.map((card) => (
                <li key={card.id} className={styles.acceleratorCardItem}>
                  {card.label}
                </li>
              ))}
            </ol>
            {rightCards.length > 0 && (
              <ol className={styles.acceleratorCardsList} start={midpoint + 1}>
                {rightCards.map((card) => (
                  <li key={card.id} className={styles.acceleratorCardItem}>
                    {card.label}
                  </li>
                ))}
              </ol>
            )}
          </div>
        </div>
      )}
    </ProductiveCard>
  );
};

export default AllocatedResources;
