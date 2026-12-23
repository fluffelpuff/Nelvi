// Workspace build admission for implementation v1.
export const NELVI_IMPLEMENTATION = 'v1';
export function matchesWorkspaceBuild(server: {releaseType?: string; buildMode?: string; implementation?: string}, releaseType: string, buildMode: string): boolean {
  return server.releaseType === releaseType && server.buildMode === buildMode && server.implementation === NELVI_IMPLEMENTATION;
}
