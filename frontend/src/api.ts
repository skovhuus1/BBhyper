export interface Session {
  setupRequired: boolean;
  user: { email: string; permissions: string[] } | null;
  csrfToken?: string;
}

export interface RuntimeCapability {
  available: boolean;
  version?: string;
}

export interface Host {
  id: string;
  name: string;
  datacenter: string;
  datacenterId: string;
  cluster: string | null;
  clusterId: string | null;
  endpoint: string;
  version: string;
  hostname: string;
  kernel: string;
  capabilities: {
    kvmDevice: boolean;
    vmCreate?: boolean;
    isoImport?: boolean;
    isoMedia?: string[];
    qemu: RuntimeCapability;
    lxc: RuntimeCapability;
    storage: RuntimeCapability;
  };
  status: string;
  lastContact: string | null;
}

export interface Resource {
  id: string;
  name: string;
  kind: string;
  externalId: string;
  node?: string;
  hostId: string;
  observedAt: string;
  status: string;
  stale: boolean;
  cpuCapacity?: number;
  memoryBytes?: number;
  totalMemory?: number;
  diskBytes?: number;
  totalDisk?: number;
}

export interface Inventory {
  hosts: Host[];
  resources: Resource[];
}

export interface VMRequest {
  name: string;
  vcpus: number;
  memoryMiB: number;
  diskGiB: number;
  iso?: string;
  start: boolean;
}

interface JobBase {
  id: string;
  hostId: string;
  status: string;
  errorCode?: string;
  attempts: number;
  createdAt: string;
}

export interface VMJob extends JobBase {
  kind: "vm.create";
  request: VMRequest;
  result?: { id: string; state: string };
}

export interface ISOJob extends JobBase {
  kind: "iso.download";
  request: { name: string; source: string; sha256?: string; catalog?: { id: string; product: string; version: string; signer: string } };
  result?: { name: string; bytes: number; sha256: string; verified: boolean; reused: boolean };
  progress?: { bytes: number; total?: number; bytesPerSecond?: number };
}

export interface CatalogImage {
  id: string;
  sourceId: string;
  product: string;
  family: string;
  series: string;
  version: string;
  architecture: string;
  filename: string;
  url: string;
  sha256: string;
  signer: string;
  bytes?: number;
  lts: boolean;
  standardUntil: string;
  supportPage: string;
  unattended?: string;
  resources: { vcpus: number; memoryMiB: number; diskGiB: number };
}

export interface CatalogSnapshot {
  images: CatalogImage[];
  sources: { id: string; verifiedAt?: string; stale: boolean }[];
}

export type Job = VMJob | ISOJob;
export type JobDetail = Job & { events: { status: string; detail?: string; at: string }[] };

export interface Feature {
  id: string;
  name: string;
  requirement: string;
  status: string;
  testStatus: string;
  dependencies: string[];
  compatibility: string;
  acceptanceCriteria: string[];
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
