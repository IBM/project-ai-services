import type { DatasourceDataSpec } from "@/types/api.types";
import type { ParsedField } from "@/utils/schemaParser";

// True when a field value counts as filled in
export function isFilledValue(value: unknown): boolean {
  if (Array.isArray(value)) return value.length > 0;
  if (typeof value === "string") return value.trim() !== "";
  return value !== undefined && value !== null;
}

/**
 * Fills the {placeholders} of an x-datasource-data URL. {datasource_id} comes from the
 * selected connector; any other placeholder is read from the sibling field named in
 * depends_on (or the placeholder name itself). Returns null while an input is missing.
 */
export function resolveDatasourceUrl(
  spec: DatasourceDataSpec,
  datasourceId: string,
  values: Record<string, unknown>,
): string | null {
  if (!datasourceId) return null;

  let missing = false;
  const url = spec.url.replace(/\{(\w+)\}/g, (_match, name: string) => {
    if (name === "datasource_id") return encodeURIComponent(datasourceId);
    const value = values[spec.depends_on?.[name] ?? name];
    if (!isFilledValue(value)) {
      missing = true;
      return "";
    }
    return encodeURIComponent(String(value));
  });

  return missing ? null : url;
}
/**
 * Orders fields so each one follows the fields it depends_on, with required fields
 * ahead of optional ones at the same level. Schema property order is not reliable
 * (JSON objects arrive unordered), so the order is derived from the schema itself.
 */
export function orderByDependency(fields: ParsedField[]): ParsedField[] {
  const byKey = new Map(fields.map((field) => [field.key, field]));

  // Number of dependency hops above the field; `seen` guards against cycles
  const depthOf = (field: ParsedField, seen: Set<string>): number => {
    if (seen.has(field.key)) return 0;
    const next = new Set(seen).add(field.key);
    const parents = Object.values(field.datasourceData?.depends_on ?? {})
      .map((key) => byKey.get(key))
      .filter((parent): parent is ParsedField => parent !== undefined);
    return parents.length === 0
      ? 0
      : 1 + Math.max(...parents.map((parent) => depthOf(parent, next)));
  };

  return fields
    .map((field, index) => ({
      field,
      index,
      depth: depthOf(field, new Set()),
      optional: field.validation?.required ? 0 : 1,
    }))
    .sort(
      (a, b) =>
        a.depth - b.depth || a.optional - b.optional || a.index - b.index,
    )
    .map(({ field }) => field);
}

// Identifies the options source of a field: its url template and the siblings it depends on
function sourceSignature(field: ParsedField): string | null {
  const spec = field.datasourceData;
  return spec ? `${spec.url}|${JSON.stringify(spec.depends_on ?? {})}` : null;
}

// Other fields that list their options from the same source as the given field
function getSameSourceFields(
  field: ParsedField,
  fields: ParsedField[],
): ParsedField[] {
  const signature = sourceSignature(field);
  if (signature === null) return [];
  return fields.filter(
    (other) => other.key !== field.key && sourceSignature(other) === signature,
  );
}

// The selected values of a field as strings, whether it holds one value or a list
function selectedValues(value: unknown): string[] {
  if (Array.isArray(value)) return value.map(String);
  return isFilledValue(value) ? [String(value)] : [];
}

/**
 * Values already chosen in other fields that draw from the same options source. A value
 * picked in one of them is not offered by the others, so a column cannot be chosen twice.
 */
export function getTakenValues(
  field: ParsedField,
  fields: ParsedField[],
  values: Record<string, unknown>,
): Set<string> {
  const taken = new Set<string>();
  for (const other of getSameSourceFields(field, fields)) {
    selectedValues(values[other.key]).forEach((item) => taken.add(item));
  }
  return taken;
}

// Drops the value just chosen in a field from the other fields that share its options source
export function releaseSharedSourceValues(
  fields: ParsedField[],
  changedKey: string,
  values: Record<string, unknown>,
): Record<string, unknown> {
  const changed = fields.find((field) => field.key === changedKey);
  if (!changed) return values;

  const claimed = new Set(selectedValues(values[changedKey]));
  const next = { ...values };
  for (const other of getSameSourceFields(changed, fields)) {
    const current = next[other.key];
    if (Array.isArray(current)) {
      next[other.key] = current.filter((item) => !claimed.has(String(item)));
    } else if (claimed.has(String(current ?? ""))) {
      next[other.key] = "";
    }
  }
  return next;
}

// The cleared value of a field, matching its type
function emptyValueFor(field: ParsedField): unknown {
  return field.type === "array" ? [] : "";
}

// Clears every datasource-backed field that depends on the changed field (or on the connector when changedKey is null)
export function clearDependentFields(
  fields: ParsedField[],
  changedKey: string | null,
  values: Record<string, unknown>,
): Record<string, unknown> {
  const next = { ...values };
  for (const field of fields) {
    const spec = field.datasourceData;
    if (!spec) continue;
    const dependsOnChanged =
      changedKey === null ||
      Object.values(spec.depends_on ?? {}).includes(changedKey);
    if (dependsOnChanged) next[field.key] = emptyValueFor(field);
  }
  return next;
}

// True when every schema-required field has a value
export function areRequiredFieldsFilled(
  fields: ParsedField[],
  values: Record<string, unknown>,
): boolean {
  return fields.every(
    (field) => !field.validation?.required || isFilledValue(values[field.key]),
  );
}
