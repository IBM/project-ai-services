const IBM_CERTIFIER = "IBM";

export const isCertifiedByIBM = (certifiedBy?: string): boolean =>
  certifiedBy === IBM_CERTIFIER;

/**
 * Comparator that places IBM-certified items before all others.
 * Returns 0 when both items share the same certification status, so it can be
 * chained in front of another comparator.
 */
export const compareByIBMCertification = (
  certifiedByA?: string,
  certifiedByB?: string,
): number => {
  const aIsIBM = isCertifiedByIBM(certifiedByA);
  const bIsIBM = isCertifiedByIBM(certifiedByB);

  if (aIsIBM === bIsIBM) {
    return 0;
  }

  return aIsIBM ? -1 : 1;
};
