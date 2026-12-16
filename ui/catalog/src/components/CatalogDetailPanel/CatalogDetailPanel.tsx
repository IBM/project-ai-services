import type { ReactNode } from "react";
import { SidePanel } from "@carbon/ibm-products";
import { SkeletonText, SkeletonPlaceholder, Button, Tag } from "@carbon/react";
import { Badge } from "@carbon/icons-react";
import { formatVersion } from "@/utils/string";
import type { CatalogAboutSection } from "@/types/api.types";
import styles from "./CatalogDetailPanel.module.scss";

export interface CatalogDetailPanelProps {
  open: boolean;
  onClose: () => void;
  title: string;
  description?: string;
  certifiedBy?: string;
  license?: string;
  techPreview?: boolean;
  badges?: ReactNode;
  about?: CatalogAboutSection[];
  isLoading?: boolean;
  error?: string | null;
  children?: ReactNode;
}

export interface CatalogDetailSectionProps {
  title: string;
  children: ReactNode;
}

// A titled section followed by a divider, shared by all catalog detail panels
export const CatalogDetailSection = ({
  title,
  children,
}: CatalogDetailSectionProps) => (
  <div>
    <section className={styles.section}>
      <h2 className={styles.sectionTitle}>{title}</h2>
      {children}
    </section>

    <div className={styles.divider} />
  </div>
);

// Renders a single field with title and value
const renderField = (title: string, value: string) => (
  <div className={styles.demoItem}>
    <div className={styles.fieldLabel}>{title}</div>
    <div className={styles.fieldValue}>{value}</div>
  </div>
);

// Renders a list of values as bullet points
const renderValueList = (title: string, values: string[]) => (
  <div className={styles.column}>
    <div className={styles.columnLabel}>{title}</div>
    <ul className={styles.bulletList}>
      {values.map((value, index) => (
        <li key={index}>{value}</li>
      ))}
    </ul>
  </div>
);

// Renders nested subsections with title/value pairs
const renderNestedFields = (
  values: Array<{ title: string; value: string }>,
) => (
  <div className={styles.twoColumns}>
    {values.map((item, index) => (
      <div key={index} className={styles.column}>
        <ul className={styles.dashList}>
          <li>{`${item.title}: ${item.value}`}</li>
        </ul>
      </div>
    ))}
  </div>
);

// Dynamically renders a section based on its structure
const renderSection = (section: CatalogAboutSection, sectionIndex: number) => {
  if (section.value) {
    const displayValue =
      section.title.toLowerCase() === "version"
        ? formatVersion(section.value)
        : section.value;
    return renderField(section.title, displayValue);
  }

  if (section.values && Array.isArray(section.values)) {
    const firstValue = section.values[0];
    if (
      typeof firstValue === "object" &&
      firstValue !== null &&
      "title" in firstValue &&
      "value" in firstValue
    ) {
      return (
        <div key={sectionIndex}>
          <div className={styles.columnLabel}>{section.title}</div>
          {renderNestedFields(
            section.values as Array<{ title: string; value: string }>,
          )}
        </div>
      );
    }

    return renderValueList(section.title, section.values as string[]);
  }

  if (section.links && section.links.length > 0) {
    return (
      <div key={sectionIndex} className={styles.assetField}>
        <div className={styles.fieldLabel}>{section.title}</div>
        {section.links.map((link) => (
          <a
            key={link.url}
            href={link.url}
            className={styles.infoLink}
            target="_blank"
            rel="noopener noreferrer"
          >
            {link.label}
          </a>
        ))}
      </div>
    );
  }

  if (section.url && section.ctaLabel) {
    return (
      <div key={sectionIndex} className={styles.assetField}>
        <div className={styles.fieldLabel}>{section.title}</div>
        <Button
          kind="tertiary"
          size="md"
          className={styles.sourceButton}
          href={section.url}
          target="_blank"
          rel="noopener noreferrer"
        >
          {section.ctaLabel}
        </Button>
      </div>
    );
  }

  if (section.url) {
    return (
      <div key={sectionIndex} className={styles.assetField}>
        <div className={styles.fieldLabel}>{section.title}</div>
        <a
          href={section.url}
          className={styles.infoLink}
          target="_blank"
          rel="noopener noreferrer"
        >
          {section.url}
        </a>
      </div>
    );
  }

  return null;
};

// Renders a top-level about section with its subsections
const renderAboutSection = (
  aboutSection: CatalogAboutSection,
  index: number,
) => {
  if (!aboutSection.sections || aboutSection.sections.length === 0) {
    return null;
  }

  // Subsections marked layout "full" span the panel width, below the column grids
  const gridSections = aboutSection.sections.filter((s) => s.layout !== "full");
  const fullWidthSections = aboutSection.sections.filter(
    (s) => s.layout === "full",
  );

  // Single-value fields sit in the field grid, unless marked layout "column",
  // which places them beside the list sections in the column grid
  const isColumnSection = (s: CatalogAboutSection) =>
    Boolean(s.values || s.url || s.links || (s.value && s.layout === "column"));

  const columnSections = gridSections.filter(isColumnSection);

  return (
    <CatalogDetailSection key={index} title={aboutSection.title}>
      {gridSections.some((s) => s.value && s.layout !== "column") && (
        <div className={styles.demoGrid}>
          {gridSections
            .filter((s) => s.value && s.layout !== "column")
            .map((section, idx) => (
              <div key={idx}>{renderSection(section, idx)}</div>
            ))}
        </div>
      )}

      {columnSections.length > 0 && (
        <div
          className={
            columnSections.length === 1
              ? styles.oneColumn
              : columnSections.length === 2
                ? styles.twoColumns
                : styles.threeColumns
          }
        >
          {columnSections.map((section, idx) => (
            <div key={idx}>{renderSection(section, idx)}</div>
          ))}
        </div>
      )}

      {fullWidthSections.length > 0 && (
        <div className={styles.fullWidthStack}>
          {fullWidthSections.map((section, idx) => (
            <div key={idx}>{renderSection(section, idx)}</div>
          ))}
        </div>
      )}
    </CatalogDetailSection>
  );
};

// Unified slide-in detail panel for catalog items (Services, Models, Digital Assistants)
const CatalogDetailPanel = ({
  open,
  onClose,
  title,
  description,
  certifiedBy,
  license,
  techPreview,
  badges,
  about,
  isLoading = false,
  error = null,
  children,
}: CatalogDetailPanelProps) => {
  if (!open) return null;

  const hasBadgesOrTags = Boolean(
    badges || certifiedBy || license || techPreview,
  );

  return (
    <SidePanel
      open={open}
      onRequestClose={onClose}
      title={title}
      includeOverlay
      placement="right"
      size="lg"
      className={styles.sidePanel}
    >
      <div className={styles.content}>
        {isLoading && (
          <div className={styles.skeletonContainer}>
            <SkeletonText
              paragraph
              lineCount={3}
              className={styles.skeletonDescription}
            />

            <div className={styles.skeletonTags}>
              <SkeletonPlaceholder className={styles.skeletonTag} />
              <SkeletonPlaceholder className={styles.skeletonTag} />
            </div>

            <div className={styles.divider} />

            <div className={styles.skeletonSection}>
              <SkeletonText heading className={styles.skeletonSectionTitle} />
              <div className={styles.skeletonGrid}>
                <div>
                  <SkeletonText lineCount={1} width="60%" />
                  <SkeletonText lineCount={1} width="80%" />
                </div>
                <div>
                  <SkeletonText lineCount={1} width="60%" />
                  <SkeletonText lineCount={1} width="80%" />
                </div>
              </div>
            </div>

            <div className={styles.divider} />

            <div className={styles.skeletonSection}>
              <SkeletonText heading className={styles.skeletonSectionTitle} />
              <SkeletonText paragraph lineCount={4} />
            </div>
          </div>
        )}

        {error && <div className={styles.errorMessage}>{error}</div>}

        {!isLoading && !error && (
          <>
            {description && <p className={styles.description}>{description}</p>}

            {hasBadgesOrTags && (
              <div className={styles.tagContainer}>
                {badges}
                {certifiedBy && (
                  <div className={styles.certifiedTag}>
                    <Badge size={16} className={styles.checkIcon} />
                    {certifiedBy}
                  </div>
                )}
                {license && (
                  <div className={styles.licenseTag}>License: {license}</div>
                )}
                {techPreview && (
                  <Tag
                    type="purple"
                    size="sm"
                    className={styles.techPreviewTag}
                  >
                    Tech preview
                  </Tag>
                )}
              </div>
            )}

            {(hasBadgesOrTags || description) && (
              <div className={styles.divider} />
            )}

            {/* Dynamically rendered about sections */}
            {about &&
              about.length > 0 &&
              about.map((aboutSection, index) =>
                renderAboutSection(aboutSection, index),
              )}

            {/* Domain-specific extra content (e.g. Supported Providers) */}
            {children}
          </>
        )}
      </div>
    </SidePanel>
  );
};

export default CatalogDetailPanel;
