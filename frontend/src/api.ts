export interface Session {
  setupRequired: boolean;
  user: { email: string; permissions: string[] } | null;
  csrfToken?: string;
}

export interface Connection {
  id: string;
  name: string;
  datacenter: string;
  datacenterId: string;
  cluster: string | null;
  clusterId: string | null;
  kind: "pve" | "pdm" | "pbs";
  endpoint: string;
  version: string;
  status: string;
  lastContact: string | null;
}

export interface Resource {
  id: string;
  name: string;
  kind: string;
  node?: string;
  vmid?: number;
  providerId: string;
  observedAt: string;
  status: string;
  isTemplate?: boolean;
  stale: boolean;
  cpuFraction?: number;
  cpuCapacity?: number;
  memoryBytes?: number;
  totalMemory?: number;
  diskBytes?: number;
  totalDisk?: number;
}

export interface Inventory {
  connections: Connection[];
  resources: Resource[];
}

export interface Feature {
  id: string;
  name: string;
  requirement: string;
  status: string;
  testStatus: string;
  dependencies: string[];
  deliveryTrack: string;
}

export class RequestError extends Error {
  constructor(public readonly status: number, public readonly code: string) {
    super(code);
  }
}

export async function api<T>(path: string, method = "GET", data?: object, csrf?: string): Promise<T> {
  const headers = new Headers({ Accept: "application/json" });
  if (data) headers.set("Content-Type", "application/json");
  if (csrf) headers.set("X-CSRF-Token", csrf);
  const response = await fetch("/api/v1" + path, {
    method,
    credentials: "same-origin",
    cache: "no-store",
    headers,
    body: data ? JSON.stringify(data) : undefined,
  });
  if (!response.ok) {
    const body = await response.json().catch(() => null);
    throw new RequestError(response.status, body?.code ?? "request_failed");
  }
  if (response.status === 204) return undefined as T;
  return response.json();
}
