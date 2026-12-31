import { api } from "./api";

// An app's own docs, with this server's addresses and settings filled in (internal/core/appdocs.go).
export type AppDocs = { docs: { site: string; url?: string; text: string }[]; urls: string[] };

export const loadAppDocs = (app: string) => api<AppDocs>(`/api/apps/${app}/docs`);

// undefined when they can't be read, as on a linked server whose nook doesn't have them yet: then no link shows
export const readAppDocs = (app: string) => loadAppDocs(app).catch(() => undefined);

export async function appsWithDocs(apps: string[]): Promise<string[]> {
  const found = await Promise.all(apps.map(readAppDocs));
  return apps.filter((_, index) => found[index]?.docs.length);
}
