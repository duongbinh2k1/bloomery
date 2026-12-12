/** Where an approved lesson applies, in words (ADR 0026). */
export function lessonReach(scope: string): string {
  if (scope === "org") return "the whole organization";
  if (scope.startsWith("unit/")) return `unit ${scope.slice("unit/".length)}`;
  return `project ${scope.replace(/^project\//, "")}`;
}
