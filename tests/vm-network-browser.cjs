const assert = require("node:assert/strict");
const { readFile } = require("node:fs/promises");
const { once } = require("node:events");
const { createServer } = require("node:http");
const { extname, resolve } = require("node:path");
const { chromium } = require("playwright-core");

let origin;
const fileID = "9ceb8321-3980-4895-8efa-7f6a26975c05";
const recoveredBytes = Buffer.from([0, 0xff, 0x7f]);
const dataFileID = "b42a32e2-bc97-4d7f-9cad-e578679c746e";
const dataDiskID = "476643da-b642-4232-975c-a544d4471d7f";
const dataRecoveredBytes = Buffer.from([0, 0xff, 0x5a]);
const dist = resolve(process.argv.slice(2).find(arg => !arg.startsWith("--")) ?? "frontend/dist");
const types = { ".html": "text/html", ".js": "text/javascript", ".css": "text/css" };
const gen = character => character.repeat(64);

async function check(browser, language, width, internetSharing = false) {
  const t = (da, en) => language === "da" ? da : en;
  const untaggedUplink = language === "en";
  const vm = { id: "guest", externalId: "vm", hostId: "host", kind: "vm", name: "Network VM", status: "stopped",
    configurationRevision: gen("a"), cpuCapacity: 2, totalMemory: 2147483648, networkVlan: 20,
    networkGeneration: gen("b"), networkMac: "52:54:00:d6:03:92" };
  const primary = { vlan: 20, generation: gen("c"), name: "Production" };
  if(process.argv.includes("--switch-map") && width>700)vm.networkGeneration=primary.generation;
  const secondary = { vlan: 42, generation: gen("d"), name: "Services" };
  if(process.argv.includes("--extra-map"))vm.additionalNetworkAdapters=[
    {slot:1,vlan:20,generation:primary.generation,model:"e1000",macAddress:"52:54:00:d6:03:93"},
    {slot:3,vlan:20,generation:primary.generation,model:"virtio-net-pci",macAddress:"52:54:00:d6:03:94"}
  ];
  const nat = { vlan: 4094, generation: gen("f"), name: "Internet sharing (NAT)", internetSharing: true };
  let rejectNAT = internetSharing;
  const host = { id: vm.hostId, name: "Lab host", status: "reachable", lastContact: new Date().toISOString(), datacenterId: "lab", datacenter: "Lab",
    capabilities: { vmCreate: true, vmDiskImport: true, vmEdit: true, vmMultipleNetworkAdapters: true, vmNetworkHotplug: true, vmCpuHotplug: true, vmMemoryHotplug: true, vmDataDisks: true, vmDataDiskConnection: true, vmDataDiskTransfer: true, vmDataDiskResize: true, vmDataDiskRemoval: true,
      recoveryDiskInventory: true, recoveryDiskImport: true, recoveryDiskAnalysis: true, recoveryDiskFileBrowse: true,
      recoveryDiskFileDownload: true, guestFirmware: { uefi: true }, kvmDevice: true, qemu: { available: true },
      guestUplinkManagement: true, ...(internetSharing ? { guestLANUplink: true, defaultLANUntagged: true, defaultLANVlan: primary.vlan, defaultLANLinkUp: language === "da" } : {}), portGroups: [primary, secondary, ...(internetSharing ? [nat] : [])] } };
  const endpoint = `/api/v1/hosts/${host.id}/vms/${vm.externalId}`;
  const repositoryPath = "/api/v1/hosts/host/backup-repositories";
  const uplinkPath = "/api/v1/hosts/host/network/uplinks";
  const port = (index, options = {}) => ({
    device: { interface: "eth" + index, mac: "52:54:00:d6:03:9" + index, index: index + 10, mtu: 1500 }, linkUp: true, ...options,
  });
  let uplinks = [port(0, { blocked: "uplink_protected" }),
    port(1, { binding: { operation: "existing", groups: [{ vlan: 20, generation: primary.generation }],
      ...(untaggedUplink ? { untagged: true, lanDefault: true } : {}) } }), port(2)];
  let previewedUplink;
  const pointList = repositoryPath + "/lab-repository/points";
  const pointPath = pointList + "/lab-point";
  const offsitePointID = "396af6c5-67f5-4afa-a389-9a8175d1bedd";
  const sharedRepositoryID = "fd2bb802-dfd0-43f9-8ee8-d6aba0552af8";
  const offsitePointPath = repositoryPath + "/" + sharedRepositoryID + "/points/" + offsitePointID;
  const destinationBase = "/api/v1/hosts/dr-host";
  const destinationRepositoryPath = destinationBase + "/backup-repositories";
  const destinationRestorePath = destinationRepositoryPath + "/" + sharedRepositoryID + "/points/" + offsitePointID + "/restores";
  let registeredSharedRepository = false;
  const repositoryChecks = [];
  const destinationNetwork = { name: "Recovery VLAN", vlan: 220, generation: gen("e") };
  const exportedBackupDisks = [];
  const diskRestoreRequests = [];
  const diskRestoreStorageID = "12b1910b-9a9f-49ac-b577-de82eea0afef";
  const restoreDataStorageID = "fbde37f2-064e-4959-bbf0-152090a75ef6";
  let restoreDataStoreAvailable = true;
  let rejectStaleRestoreDataStore = true;
  const diskStoragePath = "/mnt/bbhyper-backup-volumes/ci-usb/.bbhyper-restored-disks";
  let restoredDiskJob;
  let restoredStorageJob;
  let verifiedOffsite;
  let restoredOffsite;
  const replacementVMID = "0c7d7b00-5b63-46e7-9daf-3623f46b76f2";
  let replacementRevision = gen("6");
  let replacementAtDestination;
  let restoredAtDestination;
  let preparedOffsiteFiles;
  let expiredOffsiteFiles = false;
  const isoTest=process.argv.includes("--iso-eject");
  const ejectJobs=[];
  let lag=0;
  if(isoTest){
    host.capabilities.vmFinishInstallation=true;
    host.capabilities.vmGuestAgent=true;
    vm.guestAgentEnabled=width>700;
    if(width>700)Object.assign(vm,{iso:"ubuntu.iso",status:"running"});
    else vm.externalISO={store:"archive",path:"archive/debian.iso",revision:gen("f")};
  }
  const requests = [];
  let firstMemoryAttempt = true;
  let firstDataDiskAttempt = true;
  let diskTransferSource;
  let diskTransferJob;
  let diskResizeJob;
  let canDeleteDataDisk = false;
  let diskRemovalJob;
  let canReadRecoveryDisks = true;
  let canCreateRecovery = false;
  let wizardRequest;
  let snapshotSourceState = "running";
  let snapshotReadFailure = true;
  let snapshotRestore;
  const directoryPath = "/api/v1/identity/users";
  const customRolePath = "/api/v1/identity/roles";
  const directoryRoles = [
    { id: "super-admin", name: "Super Administrator", permissions: ["users.read", "users.manage"] },
    { id: "auditor", name: "Auditor", permissions: ["users.read"] },
  ];
  const directoryAccounts = [
    { id: "fixture-admin", username: "fixture", active: true, roles: ["super-admin"] },
  ];
  let directoryAccess = "";
  let canAcknowledge = true;
  let mirrorAccess = false;
  let mirrorPlan;
  let activeMirrors = [];
  const mirrorPath = "/api/v1/hosts/host/network/mirrors";
  const mirrorSource = { ...vm, id: "mirror-source", externalId: "7b64bbd3-aee2-4c63-ba56-3d4c822049b4",
    name: "Traffic source", status: "running" };
  const mirrorAnalyzer = { ...vm, id: "mirror-analyzer", externalId: "d9a17687-8199-4478-a935-d36668b2dd61",
    name: "Traffic analyzer", status: "running",
    additionalNetworkAdapters: [{ slot: 2, vlan: 42, macAddress: "52:54:00:d6:03:93" }] };
  const inboxDate = "2026-12-01T10:00:00Z";
  let inbox = [
    { id: "fixture-alert-critical", kind: "host.unreachable", severity: "critical", source: "Lab host", firstSeen: inboxDate },
    { id: "fixture-alert-warning", kind: "storage.capacity", severity: "warning", source: "Lab storage", firstSeen: inboxDate },
  ];
  let visibleJobs = [];
  let longInventory = false;
  const snapshotBase = "/api/v1/hosts/host/snapshot-plans";
  const vmSnapshotPath = "/api/v1/hosts/host/vms/" + vm.externalId + "/snapshots";
  const revisionForSnapshot = gen("f");
  const snapshots = [
    { id: "446dd06b-a9e1-4d0b-a4f3-a8260231dcdc", name: "Latest generation", finishedAt: "2026-11-29T11:00:00Z", location: "local" },
    { id: "5a3f8977-cf33-43f4-96be-c437866fa41a", name: "Retained generation", finishedAt: "2026-11-29T10:00:00Z", location: "local" },
  ];
  const wizardJobID = "619ee7b5-48a5-40c5-b084-0b59b4db3cae";
  const recoveryRequests = [];
  let firstFileBrowse = true;
  let recoveryReads = 0;
  const context = await browser.newContext({ viewport: { width, height: 900 } });
  try {
    await context.addInitScript(locale => localStorage.setItem("bbhyper-language", locale), language);
    if(process.argv.includes("--switch-map") && width>700)await context.addInitScript(()=>localStorage.setItem("bbhyper-color-mode","dark"));
    let order;
    let scopedBackup = false;
    let activeBackupMount = false;
    const mountedPath = "/run/bbhyper-backup-mount-01234567-aaaa-bbbb-cccc-89abcdef0123/disk";
    await context.route(origin + "/**", async route => {
      const request = route.request();
      const pathname = new URL(request.url()).pathname;
      const reply = (json, status = 200) => route.fulfill({ json, status });
      if(isoTest){
        if(pathname===endpoint+"/guest-agent")return reply({vmId:vm.externalId,state:"unresponsive"});
        if(pathname===endpoint+"/finish-installation"){
          assert.equal(request.method(),"POST");
          assert.equal(request.headers()["x-csrf-token"],"fixture");
          const input=request.postDataJSON();
          assert.equal(input.confirmed,true);
          assert.deepEqual(input.media,vm.externalISO?{external:vm.externalISO}:{name:"ubuntu.iso"});
          assert.ok(!ejectJobs.some(j=>j.id===input.id));
          const job={id:input.id,kind:"vm.finish-installation",hostId:host.id,status:"queued"};
          ejectJobs.push(job);
          return reply(job,202);
        }
        const job=ejectJobs.find(j=>pathname==="/api/v1/jobs/"+j.id);
        if(job){
          if(width>700&&job===ejectJobs[0])return reply({...job,status:"failed",errorCode:"vm_iso_locked"});
          if(!lag)lag=1;
          return reply({...job,status:"completed"});
        }
        if(pathname==="/api/v1/inventory"&&lag&&++lag>=3){
          delete vm.iso;
          delete vm.externalISO;
        }
      }
      if (pathname === "/api/v1/self-service") {
        if (!scopedBackup) return reply({templates:[],vms:[]});
        if (request.method() === "POST") {
          order = request.postDataJSON();
          return reply({...order,status:"queued"},202);
        }
        const quota = {vcpus:2,memoryMiB:2048,diskGiB:20};
        return reply({revision:"approved",templates:[{...quota,id:"linux",title:"Linux"}],quota,
          used:order ? quota : {vcpus:0,memoryMiB:0,diskGiB:0},vms:order ? [{...order,status:"queued"}] : []});
      }
      if (scopedBackup && pathname === "/api/v1/backup-namespaces") return reply([
        { hostId: "host", repositoryId: "team", userId: "fixture-admin", name: "Team A", level: "reader" },
      ]);
      if (scopedBackup && pathname === repositoryPath + "/team/points") return reply({ points: [
        { id: "team-point", vmName: "Team A backup", readable: true, virtualBytes: 2**30 },
      ]});
      if (pathname === "/api/v1/session") return reply({ csrfToken: "fixture",
        user: { id: "fixture-admin", username: "fixture", permissions: ["inventory.read", ...(isoTest?["vms.install.finish"]:[]), ...(process.argv.includes("--switch-map") && width>700 ? ["metrics.read"] : []), "vms.edit", "vms.disk.resize", "tasks.read", ...(scopedBackup ? [] : ["backups.read"]), "network.portgroups.manage", "notifications.read",
          ...(canAcknowledge ? ["notifications.ack"] : []), ...(mirrorAccess ? ["network.mirrors.manage"] : []),
          ...(diskTransferSource ? ["vms.storage.move"] : []),
          ...(canDeleteDataDisk ? ["vms.delete.disk"] : []),
          ...(directoryAccess ? ["users.read"] : []), ...(directoryAccess === "manage" ? ["users.manage", "roles.manage"] : []),
          ...(canReadRecoveryDisks ? ["backups.restore", "backups.verify", "backups.repositories.manage"] : []), ...(canCreateRecovery ? ["vms.create", "media.import"] : [])] } });
      if (pathname === endpoint + "/guest-agent") {
        assert.equal(vm.guestAgentEnabled, true);
        return reply({ vmId: vm.externalId, state: "responsive", addressesKnown: true, agentVersion: "9.0.0",
          adapterMac: vm.networkMac, adapterAddresses: ["198.51.100.32/24"], addresses: ["198.51.100.32/24"] });
      }
      if (pathname === "/api/v1/alerts/inbox") return reply({
        alerts: inbox, total: inbox.length, critical: inbox.filter(item => item.severity === "critical").length,
      });
      if (pathname === "/api/v1/alerts/fixture-alert-critical/ack") {
        assert.ok(canAcknowledge);
        assert.equal(request.method(), "POST");
        assert.equal(request.headers()["x-csrf-token"], "fixture");
        inbox = inbox.filter(item => item.id !== "fixture-alert-critical");
        return route.fulfill({ status: 204 });
      }
      if (pathname === mirrorPath && request.method() === "GET") {
        assert.ok(mirrorAccess);
        return reply(activeMirrors);
      }
      if (pathname === mirrorPath + "/preview") {
        assert.ok(mirrorAccess);
        assert.equal(request.headers()["x-csrf-token"], "fixture");
        const { id, ...selection } = request.postDataJSON();
        assert.deepEqual(selection, { sourceVM: mirrorSource.externalId, sourceSlot: 0,
          analyzerVM: mirrorAnalyzer.externalId, analyzerSlot: 2 });
        mirrorPlan = { id, ...selection, sourceVlan: 20, analyzerVlan: 42,
          sourcePort: "4572045f-3ac3-4f3d-b308-5b3cd30a4406", analyzerPort: "9465575e-b7f2-4ffb-801a-09c521f7ac07", previewToken: "fixture" };
        return reply(mirrorPlan);
      }
      if (pathname === mirrorPath && request.method() === "POST") {
        assert.ok(mirrorAccess);
        assert.equal(request.headers()["x-csrf-token"], "fixture");
        assert.deepEqual(request.postDataJSON(), mirrorPlan);
        const { previewToken, ...confirmed } = mirrorPlan;
        activeMirrors = [confirmed];
        return route.fulfill({ status: 204 });
      }
      if (mirrorPlan && pathname === mirrorPath + "/" + mirrorPlan.id + "/stop") {
        assert.ok(mirrorAccess);
        assert.equal(request.headers()["x-csrf-token"], "fixture");
        assert.equal(request.method(), "POST");
        activeMirrors = [];
        return route.fulfill({ status: 204 });
      }
      if (pathname === uplinkPath && request.method() === "GET") return reply(uplinks);
      if (pathname === uplinkPath + "/preview") {
        assert.equal(request.headers()["x-csrf-token"], "fixture");
        const { id, ...change } = request.postDataJSON();
        assert.deepEqual(change, { interface: "eth2", vlans: [42], ...(untaggedUplink ? { untagged: true } : {}) });
        const plan = { device: uplinks[2].device, after: { operation: id, groups: [{ vlan: 42, generation: secondary.generation }],
          ...(change.untagged ? { untagged: true } : {}) }, previewToken: "fixture" };
        previewedUplink = { id, ...plan };
        return reply(plan);
      }
      if (pathname === uplinkPath) {
        assert.deepEqual(request.postDataJSON(), previewedUplink);
        uplinks[2] = { ...uplinks[2], binding: previewedUplink.after };
        return reply({ id: previewedUplink.id }, 202);
      }
      if (pathname === directoryPath && request.method() === "GET") {
        assert.ok(directoryAccess);
        const search = new URL(request.url()).searchParams.get("search");
        const accounts = directoryAccounts.filter(account => account.username.includes(search ?? ""));
        return reply({ accounts, roles: directoryRoles, total: accounts.length, assignablePermissions: ["inventory.read", "users.read"] });
      }
      if (pathname === customRolePath || pathname === customRolePath + "/custom-role") {
        assert.equal(directoryAccess, "manage");
        assert.equal(request.headers()["x-csrf-token"], "fixture");
        const input = request.postDataJSON();
        if (request.method() === "POST") {
          assert.deepEqual(input, { name: "Lab inventory", permissions: ["inventory.read"] });
          const createdRole = { ...input, custom: true, id: "custom-role", revision: 1 };
          directoryRoles.push(createdRole);
          return reply(createdRole, 201);
        }
        const index = directoryRoles.findIndex(role => role.id === "custom-role");
        assert.ok(index >= 0);
        if (request.method() === "PATCH") {
          assert.deepEqual(input, { name: "Lab inventory", permissions: [], revision: 1 });
          directoryRoles[index] = { ...directoryRoles[index], ...input, revision: 2 };
          return reply(directoryRoles[index]);
        }
        assert.equal(request.method(), "DELETE");
        assert.deepEqual(input, { revision: 2 });
        directoryRoles.splice(index, 1);
        return route.fulfill({ status: 204 });
      }
      if (pathname === directoryPath || pathname.startsWith(directoryPath + "/")) {
        assert.equal(directoryAccess, "manage");
        assert.equal(request.headers()["x-csrf-token"], "fixture");
        if (pathname === directoryPath) {
          assert.equal(request.method(), "POST");
          const input = request.postDataJSON();
          assert.deepEqual(input, { username: "test-operator", password: "fixture-password", roleId: "super-admin" });
          directoryAccounts.push({ id: "fixture-operator", username: input.username, active: true, roles: [input.roleId] });
          return reply({ id: "fixture-operator" }, 201);
        }
        assert.equal(pathname, directoryPath + "/fixture-operator");
        assert.equal(request.method(), "PATCH");
        const account = directoryAccounts[1];
        const input = request.postDataJSON();
        if (input.roleId) {
          assert.deepEqual(input, { roleId: "auditor" });
          account.roles = [input.roleId];
        } else {
          assert.deepEqual(input, { active: false });
          account.active = false;
        }
        return route.fulfill({ status: 204 });
      }
      if (pathname === "/api/v1/hosts/host/storage/recovery-disks") {
        assert.equal(request.method(), "GET");
        if (++recoveryReads === 1) return reply({ error: { code: "recovery_disks_unavailable" } }, 503);
        return reply({ zfsState: "unavailable", disks: [
          { vmId: "d1799ea2-7622-4c12-8795-5f5a92855fa7", name: "disk.qcow2", format: "qcow2", sizeBytes: 2 ** 32, revision: gen("e"), retired: true },
          { vmId: "b83ae630-9909-40d1-a2a8-919933f86457", name: "disk.qcow2", format: "qcow2", revision: gen("f"), review: true },
        ] });
      }
      if (pathname === "/api/v1/hosts/host/storage/recovery-disk-analysis") {
        assert.equal(request.method(), "POST");
        assert.equal(request.headers()["x-csrf-token"], "fixture");
        assert.ok(canReadRecoveryDisks);
        const source = request.postDataJSON();
        if (source.vmId === "d1799ea2-7622-4c12-8795-5f5a92855fa7") {
          assert.deepEqual(source, { vmId: "d1799ea2-7622-4c12-8795-5f5a92855fa7", revision: gen("e") });
          return reply({ source, header: "standalone", check: "consistent", version: 3, virtualBytes: 2 ** 32,
            partitions: { scheme: "gpt", state: "backup-only", sectorBytes: 512,
              partitions: [{ number: 1, startSector: "2048", sectors: "32768", type: "c12a7328-f81f-11d2-ba4b-00a0c93ec93b", name: "EFI" }] } });
        }
        assert.deepEqual(source, { vmId: "b83ae630-9909-40d1-a2a8-919933f86457", revision: gen("f") });
        return reply({ source, header: "requires-backing", check: "not-run", backingName: "base.qcow2", version: 3, virtualBytes: 2 ** 32 });
      }
      if (pathname === "/api/v1/hosts/host/storage/recovery-disk-files") {
        assert.equal(request.method(), "POST");
        assert.equal(request.headers()["x-csrf-token"], "fixture");
        assert.ok(canReadRecoveryDisks);
        const { source, action, device, pathBase64, offset } = request.postDataJSON();
        assert.deepEqual(source, { vmId: "d1799ea2-7622-4c12-8795-5f5a92855fa7", revision: gen("e") });
        if (action === "filesystems") {
          if (firstFileBrowse) {
            firstFileBrowse = false;
            return reply({ code: "recovery_disk_files_unavailable" }, 503);
          }
          return reply({ action, filesystems: [{ device: "/dev/sda1", type: "ext4" }] });
        }
        assert.equal(device, "/dev/sda1");
        const path = Buffer.from(pathBase64, "base64");
        if (path.equals(Buffer.from("/dokumenter/\xff", "latin1"))) return reply({ action, kind: "file" });
        if (action === "entry") {
          assert.equal(path.toString(), "/dokumenter");
          return reply({ action, kind: "directory" });
        }
        assert.equal(action, "directory");
        if (path.toString() === "/") {
          assert.equal(offset ?? 0, 0);
          return reply({ action, entries: [{ name: "dokumenter" }] });
        }
        assert.equal(path.toString(), "/dokumenter");
        if (offset === 200) return reply({ action, entries: [{ name: "sidste.txt" }] });
        return reply({ action, nextOffset: 200, entries: [{ name: "�", nameBase64: "/w==" }] });
      }
      if (pathname === "/api/v1/hosts/host/storage/recovery-disk-file-export") {
        assert.equal(request.method(), "POST");
        assert.equal(request.headers()["x-csrf-token"], "fixture");
        assert.ok(canReadRecoveryDisks);
        const { source, action, device, pathBase64 } = request.postDataJSON();
        assert.deepEqual(source, { vmId: "d1799ea2-7622-4c12-8795-5f5a92855fa7", revision: gen("e") });
        assert.equal(action, "entry");
        assert.equal(device, "/dev/sda1");
        assert.deepEqual(Buffer.from(pathBase64, "base64"), Buffer.from("/dokumenter/\xff", "latin1"));
        return reply({ id: fileID, name: "bevis.bin", bytes: 3, sha256: gen("c"),
          expiresAt: new Date(Date.now() + 30 * 60 * 1000).toISOString() }, 201);
      }
      if (pathname === "/api/v1/recovery-files/" + fileID) {
        assert.equal(request.method(), "GET");
        return route.continue();
      }
      if (pathname === "/api/v1/hosts/host/protection") return reply([]);
      if (pathname === "/api/v1/backup-hosts") return reply([{ ...host, fileRecoveryAvailable: true, mountAvailable: true, diskRestoreAvailable: true,
        diskRestoreStorageAvailable: true, diskRestoreOffsiteAvailable: true, offsiteVerificationAvailable: true,
        offsiteFileRecoveryAvailable: true, vmRestoreAvailable: true },
      { id: "dr-host", name: "Recovery host", datacenter: "Disaster recovery", vmRestoreAvailable: true }]);
      if (pathname === "/api/v1/hosts/host/backup-restore-target") return reply({
        available: true, offsite: true, portGroups: [], networkMapping: true,
        dataStores: [{ id: diskRestoreStorageID, name: "Origin storage", freeBytes: 4 * 2 ** 30 }],
      });
      if (pathname === destinationBase + "/backup-restore-target") return reply({
        available: true, offsite: true, networkMapping: true, portGroups: [destinationNetwork],
        canReplace: true, replacementVms: [{ id: replacementVMID, name: "Existing VM", revision: replacementRevision, mountedDataDisks: true }],
        zfsPools: [{ guid: "18446744073709551614", name: "recovery-zfs" }],
        dataStores: restoreDataStoreAvailable ? [{ id: restoreDataStorageID, name: "Recovery data store", freeBytes: 14 * 2 ** 30 }] : [],
      });
      if (pathname === destinationRepositoryPath) return reply({
        repositories: [
          { id: "dr-sftp", name: "Other SFTP repository", kind: "sftp", available: true },
          ...(registeredSharedRepository ? [{ id: sharedRepositoryID, name: "Recovery SFTP", kind: "sftp", available: true }] : []),
        ],
      });
      if ([destinationRepositoryPath + "/sftp/test", destinationRepositoryPath + "/sftp", repositoryPath + "/sftp/test"].includes(pathname)) {
        assert.equal(request.method(), "POST");
        assert.equal(request.headers()["x-csrf-token"], "fixture");
        const registering = pathname === destinationRepositoryPath + "/sftp";
        const input = request.postDataJSON();
        if (input.probeHostKey) {
          assert.equal(registering, false);
          assert.deepEqual(input, { host: "backup.example.test", port: 22, probeHostKey: true });
          return reply({ ready: false, probeCleaned: false, hostFingerprint: "SHA256:" + "A".repeat(43), hostKeyAlgorithm: "ssh-ed25519" });
        }
        assert.deepEqual(request.postDataJSON(), {
          repositoryId: sharedRepositoryID, host: "backup.example.test", port: 22, user: "recovery",
          remotePath: "/vault", hostFingerprint: "SHA256:" + "A".repeat(43), password: "fixture-password",
          privateKey: "", bandwidthKiBps: 0,
          ...(registering ? { name: "Recovery SFTP", recoveryIdentity: "fixture-recovery-key" } : {}),
        });
        repositoryChecks.push(pathname);
        if (registering) registeredSharedRepository = true;
        return reply({ ready: true, probeCleaned: true });
      }
      if (pathname === destinationRestorePath) {
        if (request.method() === "GET") return reply([replacementAtDestination, restoredAtDestination].filter(Boolean));
        const { id, ...input } = request.postDataJSON();
        assert.equal(request.headers()["x-csrf-token"], "fixture");
        if (input.replaceVmId) {
          assert.deepEqual(input, { manifestSha256: gen("b"), replaceVmId: replacementVMID, replaceRevision: replacementRevision,
            confirmName: "Existing VM", offsite: true, networkVlan: 220, networkGeneration: gen("e"),
            additionalNetworks: [{ slot: 1, vlan: 220, generation: gen("e") }, { slot: 3, vlan: 0 }] });
          if (replacementRevision === gen("6")) {
            replacementRevision = gen("7");
            return reply({ code: "backup_restore_target_changed" }, 409);
          }
          replacementAtDestination = { id, kind: "backup.restore", status: "recovery_required", createdAt: new Date().toISOString(),
            request: { ...input, repositoryId: sharedRepositoryID, pointId: offsitePointID }, errorCode: "backup_restore_replacement_unconfirmed" };
          return reply(replacementAtDestination, 202);
        }
        assert.deepEqual(input, { manifestSha256: gen("b"), name: "Recovered VM", offsite: true, networkVlan: 220,
          zfsPoolGuid: "18446744073709551614", dataStorageId: restoreDataStorageID, networkGeneration: gen("e"),
          additionalNetworks: [{ slot: 1, vlan: 220, generation: gen("e") }, { slot: 3, vlan: 0 }] });
        if (rejectStaleRestoreDataStore) {
          rejectStaleRestoreDataStore = false;
          restoreDataStoreAvailable = false;
          return reply({ code: "backup_restore_data_storage_unavailable" }, 409);
        }
        restoredAtDestination = { id, kind: "backup.restore", status: "completed", createdAt: new Date().toISOString(),
          request: { ...input, repositoryId: sharedRepositoryID, pointId: offsitePointID },
          result: { vmId: id, vmName: "Recovered VM", zfsPoolGuid: input.zfsPoolGuid, dataStorageId: input.dataStorageId } };
        return reply(restoredAtDestination, 202);
      }
      if (replacementAtDestination && pathname === "/api/v1/jobs/" + replacementAtDestination.id + "/resume-backup-replacement") {
        assert.equal(request.method(), "POST");
        assert.equal(request.headers()["x-csrf-token"], "fixture");
        replacementAtDestination = { ...replacementAtDestination, status: "completed", errorCode: undefined,
          result: { vmId: replacementVMID, vmName: "Existing VM" } };
        return reply({ status: "queued" }, 202);
      }
      if (pathname === "/api/v1/hosts/host/backup-disk-restore-targets") return reply([
        { id: diskRestoreStorageID, name: "CI USB", freeBytes: 4 * 2 ** 30, capacityBytes: 8 * 2 ** 30, externalDrive: true }
      ]);
      if (pathname === repositoryPath) return reply({ repositories: [
        { id: "lab-repository", name: "Lab backup", available: true },
        { id: sharedRepositoryID, name: "Lab SFTP", kind: "sftp", available: true },
      ] });
      if (pathname === offsitePointPath + "/file-preparations") {
        if (request.method() === "GET") return reply([preparedOffsiteFiles].filter(Boolean));
        assert.equal(request.method(), "POST");
        assert.equal(request.headers()["x-csrf-token"], "fixture");
        const { id, manifestSha256 } = request.postDataJSON();
        assert.equal(manifestSha256, gen("b"));
        const source = { repositoryId: sharedRepositoryID, pointId: offsitePointID, manifestSha256, offsite: true };
        preparedOffsiteFiles = { id, status: "completed", request: source,
          result: { id, ...source, preparedAt: new Date().toISOString(), expiresAt: new Date(Date.now() + 45 * 60 * 1000).toISOString(),
            disks: { systemBytes: 2 ** 32, dataDisks: [{ id: dataDiskID, slot: 2, sizeGiB: 8 }] } } };
        return reply({ id, status: "running", phase: "backup_file_prepare_on_host", request: source }, 202);
      }
      if (pathname === offsitePointPath + "/files" || pathname === offsitePointPath + "/file-export") {
        assert.equal(request.method(), "POST");
        assert.equal(request.headers()["x-csrf-token"], "fixture");
        const { action, offsiteStageId, diskId, manifestSha256, pathBase64 } = request.postDataJSON();
        assert.equal(offsiteStageId, preparedOffsiteFiles.id);
        assert.equal(manifestSha256, gen("b"));
        if (expiredOffsiteFiles) return reply({ code: "backup_file_preparation_expired" }, 410);
        if (action === "filesystems") return reply({ action, filesystems: [{ device: "/dev/sda1", type: "ext4" }] });
        assert.equal(diskId, dataDiskID);
        const path = Buffer.from(pathBase64, "base64").toString();
        if (action === "directory") {
          assert.equal(path, "/");
          return reply({ action, entries: [{ name: "bevis.bin" }] });
        }
        assert.equal(path, "/bevis.bin");
        if (pathname.endsWith("/files")) return reply({ action, kind: "file" });
        return reply({ id: dataFileID, name: "bevis.bin", bytes: 3, sha256: gen("c"),
          expiresAt: new Date(Date.now() + 30 * 60 * 1000).toISOString() }, 201);
      }
      if (pathname === offsitePointPath + "/verifications" || pathname === offsitePointPath + "/disk-restores") {
        const verification = pathname.endsWith("/verifications");
        if (request.method() === "GET") {
          assert.equal(new URL(request.url()).searchParams.get("offsite"), "true");
          return reply([verification ? verifiedOffsite : restoredOffsite].filter(Boolean));
        }
        assert.equal(request.method(), "POST");
        assert.equal(request.headers()["x-csrf-token"], "fixture");
        const input = request.postDataJSON();
        assert.equal(input.offsite, true);
        assert.equal(input.manifestSha256, gen("b"));
        const source = { repositoryId: sharedRepositoryID, pointId: offsitePointID, manifestSha256: input.manifestSha256, offsite: true };
        if (verification) {
          verifiedOffsite = { id: input.id, status: "completed", request: source, createdAt: "2026-02-01T10:00:00Z",
            result: { ...source, verifiedAt: "2026-02-01T10:01:00Z", files: 2,
              vm: { name: "Source VM", additionalNetworkAdapters: [{ slot: 1, vlan: 24 }, { slot: 3, vlan: 51 }] },
              disks: { systemBytes: 2 ** 32, dataDisks: [{ id: dataDiskID, slot: 2, sizeGiB: 8 }] } } };
          return reply(verifiedOffsite, 202);
        }
        assert.equal(input.diskId, dataDiskID);
        restoredOffsite = { id: input.id, status: "completed", request: { ...source, diskId: input.diskId },
          result: { diskName: "restore-" + input.id + ".qcow2", restoredAt: "2026-02-01T10:02:00Z", virtualBytes: 8 * 2 ** 30 } };
        return reply(restoredOffsite, 202);
      }
      if (pathname === pointList) return reply({ points: [{ id: "lab-point", vmName: "Backup VM",
        createdAt: "2026-02-01T10:00:00Z", virtualBytes: 2 ** 32, manifestSha256: gen("a"), readable: true,
        dataDisks: [{ id: dataDiskID, slot: 2, sizeGiB: 8 }] }] });
      if (pathname === pointPath + "/mount") {
        assert.equal(request.method(), "POST");
        assert.equal(request.headers()["x-csrf-token"], "fixture");
        assert.ok(canReadRecoveryDisks);
        const input = request.postDataJSON();
        if (input.action === "start") {
          assert.deepEqual(input, { action: "start", manifestSha256: gen("a"), diskId: dataDiskID, device: "/dev/sda1" });
          activeBackupMount = true;
          return reply({ state: "preparing" });
        }
        assert.ok(["status", "stop"].includes(input.action));
        assert.deepEqual(Object.keys(input), ["action"]);
        if (input.action === "stop") {
          activeBackupMount = false;
          return reply({ state: "stopping" });
        }
        return reply(activeBackupMount ? { state: "mounted", device: "/dev/sda1", diskId: dataDiskID, mountpoint: mountedPath } : { state: "idle" });
      }
      if (pathname === pointPath + "/files" || pathname === pointPath + "/file-export") {
        assert.equal(request.method(), "POST");
        assert.equal(request.headers()["x-csrf-token"], "fixture");
        assert.ok(canReadRecoveryDisks);
        const { manifestSha256, action, device, pathBase64, source, diskId } = request.postDataJSON();
        assert.equal(manifestSha256, gen("a"));
        assert.equal(source, undefined);
        assert.ok(diskId === undefined || diskId === dataDiskID);
        if (action === "filesystems") return reply({ action, filesystems: [{ device: "/dev/sda1", type: "ext4" }] });
        assert.equal(device, "/dev/sda1");
        const location = Buffer.from(pathBase64, "base64").toString();
        if (action === "directory") {
          assert.equal(location, "/");
          return reply({ action, entries: [{ name: "bevis.bin" }] });
        }
        assert.equal(action, "entry");
        assert.equal(location, "/bevis.bin");
        if (pathname.endsWith("/files")) return reply({ action, kind: "file" });
        exportedBackupDisks.push(diskId);
        return reply({ id: diskId === dataDiskID ? dataFileID : fileID, name: "bevis.bin", bytes: 3, sha256: gen("c"),
          expiresAt: new Date(Date.now() + 30 * 60 * 1000).toISOString() }, 201);
      }
      if (pathname === pointPath + "/disk-restores") {
        if (request.method() === "GET") return reply([restoredStorageJob, restoredDiskJob].filter(Boolean));
        assert.equal(request.method(), "POST");
        assert.equal(request.headers()["x-csrf-token"], "fixture");
        const input = request.postDataJSON();
        diskRestoreRequests.push(input);
        assert.equal(input.diskId, dataDiskID);
        assert.equal(input.manifestSha256, gen("a"));
        assert.equal(input.storageId, diskRestoreRequests.length < 3 ? undefined : diskRestoreStorageID);
        if (diskRestoreRequests.length === 1) return reply({ error: { code: "host_unavailable" } }, 503);
        const job = { id: input.id, kind: "backup.restore-disk", status: "running",
          request: { repositoryId: "lab-repository", pointId: "lab-point", manifestSha256: input.manifestSha256, diskId: input.diskId,
            storageId: input.storageId } };
        const completed = { ...job, status: "completed", result: { diskName: "restore-" + input.id + ".qcow2",
          restoredAt: "2026-02-01T10:01:00Z", virtualBytes: 8 * 2 ** 30 } };
        if (input.storageId) {
          restoredStorageJob = { ...completed, result: { ...completed.result, directory: diskStoragePath, storageName: "CI USB" } };
        } else {
          restoredDiskJob = completed;
        }
        return reply(job, 202);
      }
      if (pathname === "/api/v1/recovery-files/" + dataFileID) {
        assert.equal(request.method(), "GET");
        return route.continue();
      }
      if (pathname === pointPath + "/test-results") return reply({ reports: [] });
      if (pathname === snapshotBase) return reply([{ id: gen("5"), vmId: vm.externalId, vmName: vm.name,
        revision: gen("8"), enabled: true, cron: "0 2 * * *", keep: 2, nextRunAt: "2026-11-30T02:00:00Z" }]);
      if (pathname === vmSnapshotPath && request.method() === "GET") {
        if (snapshotReadFailure) {
          snapshotReadFailure = false;
          return reply({ error: { code: "snapshot_restore_unavailable" } }, 409);
        }
        return reply({ sourceRevision: revisionForSnapshot, sourceState: snapshotSourceState, restoreCapable: true, replaceCapable: true, generations: snapshots });
      }
      if (snapshots.some(item => pathname === "/api/v1/hosts/host/snapshot-generations/" + item.id + "/restores")) {
        const generationId = pathname.split("/").at(-2);
        if (request.method() === "GET") {
          const tracked = new URL(request.url()).searchParams.get("jobId");
          if (tracked) assert.equal(tracked,snapshotRestore?.id);
          return reply(snapshotRestore?.request.generationId === generationId && tracked===snapshotRestore.id ? [snapshotRestore] : []);
        }
        assert.equal(request.headers()["x-csrf-token"], "fixture");
        assert.equal(request.method(), "POST");
        const restore = request.postDataJSON();
        snapshotRestore = { id: restore.id, kind: "vm.filesystem.restore", status: "queued", hostId: host.id,
          createdAt: new Date().toISOString(), attempts: 1, events: [],
          request: { ...restore, sourceVmId: vm.externalId, vmId: restore.replaceVmId || restore.id, replaceOperationId: restore.replaceVmId && restore.id, generationId } };
        return reply(snapshotRestore, 202);
      }
      if (pathname.startsWith(repositoryPath + "/") || pathname.startsWith("/api/v1/hosts/host/backup-") ||
          pathname.startsWith("/api/v1/hosts/host/snapshot-")) return reply([]);
      if (pathname === "/api/v1/hosts/host/disk-imports") {
        assert.equal(request.method(), "POST");
        assert.equal(request.headers()["x-csrf-token"], "fixture");
        const recovery = request.postDataJSON();
        recoveryRequests.push(recovery);
        if (recoveryRequests.length === 1) return reply({ error: { code: "host_unavailable" } }, 503);
        return reply({ id: recovery.id, kind: "vm.import", status: "queued", request: recovery }, 202);
      }
      if (pathname === "/api/v1/inventory/host-samples/metrics") return reply({
        stale:false,bucketSeconds:60,points:[1,2,3].map(n=>({
          at:new Date(Date.UTC(2026,1,1,10,n)).toISOString(),receiveBytesPerSecond:n*125000,sendBytesPerSecond:n===2?null:125000
        }))
      });
      if (pathname === "/api/v1/inventory") return reply({ hosts: [host], resources: [vm,
        ...(process.argv.includes("--switch-map")?[{id:"host-samples",hostId:host.id,name:host.name,kind:"host",status:"running"}]:[]), ...(diskTransferSource ? [diskTransferSource] : []),
        ...(mirrorAccess ? [mirrorSource, mirrorAnalyzer] : []), ...(longInventory ?
        Array.from({ length: 14 }, (_, index) => ({ ...vm, id: "guest-" + index, externalId: "vm-" + index, name: "Tree guest " + index })) : [])] });
      if (pathname === "/api/v1/hosts/host/vms" && request.method() === "POST") {
        wizardRequest = request.postDataJSON();
        return reply({ id: wizardJobID, status: "queued" }, 202);
      }
      if (pathname === "/api/v1/jobs") return reply(visibleJobs);
      if (pathname === "/api/v1/jobs/running-count") return reply({ running: visibleJobs.filter(job => job.status === "running").length });
      if (pathname === endpoint + "/disk-resize") {
        assert.equal(request.method(), "POST");
        assert.equal(request.headers()["x-csrf-token"], "fixture");
        const change = request.postDataJSON();
        assert.equal(change.revision, vm.configurationRevision);
        const disk = vm.dataDisks.find(disk => disk.id === change.dataDiskId);
        assert.ok(disk);
        assert.ok(change.diskGiB > disk.sizeGiB);
        disk.sizeGiB = change.diskGiB;
        vm.configurationRevision = gen("f");
        diskResizeJob = { id: change.id, kind: "vm.disk.resize", status: "completed", hostId: host.id,
          createdAt: new Date().toISOString(), attempts: 1, events: [],
          request: { vmId: vm.externalId, revision: change.revision, diskGiB: change.diskGiB, dataDiskId: change.dataDiskId },
          result: { id: vm.externalId, revision: vm.configurationRevision, diskGiB: change.diskGiB, dataDiskId: change.dataDiskId } };
        return reply(diskResizeJob, 202);
      }
      if (["/configuration", "/network-adapters", "/network-hotplug", "/cpu-hotplug", "/memory-hotplug", "/data-disks"].some(path => pathname === endpoint + path)) {
        assert.equal(request.method(), "PATCH");
        assert.equal(request.headers()["x-csrf-token"], "fixture");
        const change = request.postDataJSON();
        requests.push(change);
        if (change.networkVlan === nat.vlan && rejectNAT) {
          rejectNAT = false;
          return reply({ error: { code: "host_unavailable" } }, 503);
        }
        if (pathname === endpoint + "/data-disks") {
          if ("controller" in change) {
            vm.dataDiskController = change.controller;
          } else if (change.connection) {
            const disk = vm.dataDisks.find(disk => disk.id === change.connection.diskId);
            assert.equal(vm.status, "stopped");
            assert.ok(disk);
            disk.disconnected = change.connection.action === "disconnect";
            disk.attached = false;
          } else if (change.transfer) {
            assert.deepEqual(change.transfer, {
              sourceVmId: diskTransferSource.externalId,
              sourceRevision: diskTransferSource.configurationRevision,
              diskId: diskTransferSource.dataDisks[0].id,
            });
            diskTransferJob = { id: change.id, kind: "vm.edit", status: "recovery_required", hostId: host.id,
              errorCode: "vm_data_disk_transfer_pending", createdAt: new Date().toISOString(), attempts: 4, events: [],
              request: { vmId: vm.externalId, revision: change.revision, dataDiskTransfer: change.transfer } };
            return reply(diskTransferJob, 202);
          } else if (change.removal) {
            assert.equal(canDeleteDataDisk, true);
            assert.equal(vm.status, "stopped");
            assert.equal(change.revision, vm.configurationRevision);
            assert.equal(change.removal.confirmName, vm.name);
            assert.equal(vm.dataDisks.find(disk => disk.id === change.removal.diskId)?.disconnected, true);
            diskRemovalJob = { id: change.id, kind: "vm.edit", status: "recovery_required", hostId: host.id,
              errorCode: "vm_data_disk_remove_pending", createdAt: new Date().toISOString(), attempts: 4, events: [],
              request: { vmId: vm.externalId, revision: change.revision, dataDiskRemoval: change.removal } };
            return reply(diskRemovalJob, 202);
          } else if (vm.status === "running" && firstDataDiskAttempt) {
            firstDataDiskAttempt = false;
            return reply({ error: { code: "host_unavailable" } }, 503);
          } else {
            const disks = vm.dataDisks ?? (vm.dataDisks = []);
            disks.push({ id: change.id, slot: disks.length + 1, sizeGiB: change.diskGiB, attached: vm.status === "running",
              ...(change.storageId ? { storageId: change.storageId, backing: { device: "/dev/vdb1", disks: ["/dev/vdb"] } } : {}) });
          }
        } else if (pathname === endpoint + "/memory-hotplug") {
          if ("capacityMiB" in change) {
            vm.memoryHotplug = { baseMiB: vm.totalMemory / 2 ** 20, capacityMiB: change.capacityMiB };
          } else if (firstMemoryAttempt) {
            firstMemoryAttempt = false;
            return reply({ error: { code: "host_unavailable" } }, 503);
          } else {
            vm.totalMemory = change.memoryMiB * 2 ** 20;
            vm.installedMemoryMiB = change.memoryMiB;
          }
        } else if (pathname === endpoint + "/cpu-hotplug") {
          if ("capacity" in change) vm.cpuHotplugCapacity = change.capacity;
          else Object.assign(vm, { cpuCapacity: change.vcpus, actualVcpus: change.vcpus });
        } else if ("enabled" in change) {
          vm.networkHotplug = change.enabled;
        } else if (change.adapter) {
          if (change.adapter.slot === 0) {
            Object.assign(vm, { networkVlan: change.adapter.vlan, networkGeneration: change.adapter.generation });
          } else {
            vm.additionalNetworkAdapters.push({ ...change.adapter, macAddress: "52:54:00:d6:03:93" });
          }
        } else if (change.adapters) {
          vm.additionalNetworkAdapters = change.adapters.map(adapter => ({ ...adapter, macAddress: "52:54:00:d6:03:93" }));
        } else {
          Object.assign(vm, { networkVlan: change.networkVlan, networkGeneration: change.networkGeneration });
        }
        vm.configurationRevision = gen((requests.length % 16).toString(16));
        return reply({ id: change.id }, 202);
      }
      if (diskTransferJob && pathname === "/api/v1/jobs/" + diskTransferJob.id + "/resume-vm-data-disk-transfer") {
        assert.equal(request.method(), "POST");
        assert.equal(request.headers()["x-csrf-token"], "fixture");
        const [disk] = diskTransferSource.dataDisks.splice(0, 1);
        vm.dataDisks.push({ ...disk, slot: vm.dataDisks.length + 1, disconnected: false });
        diskTransferJob.status = "completed";
        diskTransferJob.errorCode = undefined;
        return route.fulfill({ status: 204 });
      }
      if (diskRemovalJob && pathname === "/api/v1/jobs/" + diskRemovalJob.id + "/resume-vm-data-disk-removal") {
        assert.equal(request.method(), "POST");
        assert.equal(request.headers()["x-csrf-token"], "fixture");
        vm.dataDisks = vm.dataDisks.filter(disk => disk.id !== diskRemovalJob.request.dataDiskRemoval.diskId);
        diskRemovalJob.status = "completed";
        diskRemovalJob.errorCode = undefined;
        return route.fulfill({ status: 204 });
      }
      if (pathname.startsWith("/api/v1/jobs/")) {
        const id = pathname.split("/").at(-1);
        if (diskResizeJob?.id === id) return reply(diskResizeJob);
        if (diskRemovalJob?.id === id) return reply(diskRemovalJob);
        if (diskTransferJob?.id === id) return reply(diskTransferJob);
        if (snapshotRestore?.id === id) return reply(snapshotRestore);
        const recovery = recoveryRequests.find(job => job.id === id);
        return reply(recovery ? { id, kind: "vm.import", status: "completed", hostId: host.id,
          createdAt: new Date().toISOString(), attempts: 1, events: [], request: recovery,
          result: { state: "completed", vmId: id, virtualBytes: recovery.source.virtualBytes } } :
          { id, kind: "vm.edit", status: "completed", hostId: host.id,
            createdAt: new Date().toISOString(), attempts: 1, events: [], request: { vmId: vm.externalId, name: vm.name } });
      }
      if (pathname === "/api/v1/identity/access") return reply([]);
      if (pathname.startsWith("/api/")) return reply({});
      const file = pathname === "/" ? "index.html" : pathname.slice(1);
      try { return await route.fulfill({ body: await readFile(resolve(dist, file)), contentType: types[extname(file)] }); }
      catch { return route.fulfill({ status: 404 }); }
    });

    const page = await context.newPage();
    const errors = [];
    page.on("pageerror", error => errors.push(error.stack ?? error.message));
    await page.goto(origin);
    const navigation = page.getByRole("button", { name: t("Navigation", "Navigation"), exact: true });
    const inventoryToggle = page.getByRole("button", { name: t("Inventar", "Inventory"), exact: true });
    const placement = page.getByRole("navigation", { name: t("Placering", "Location") });
    await placement.getByText(t("Alle datacentre", "All datacenters")).waitFor();
    await page.getByRole("heading", { name: t("Seneste opgaver", "Recent jobs") }).waitFor();
    assert.equal(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth), true);
    if (width < 700) {
      assert.equal(await navigation.getAttribute("aria-expanded"), "false");
      await navigation.press("Enter");
      if (await inventoryToggle.getAttribute("aria-expanded") === "false") await inventoryToggle.press("Enter");
      const tree = page.getByRole("navigation", { name: t("Ressourcetræ", "Resource tree") });
      await tree.waitFor();
      await tree.getByRole("button", { name: t("Alle datacentre", "All datacenters") }).press("Escape");
      assert.equal(await navigation.getAttribute("aria-expanded"), "false");
      assert.equal(await navigation.evaluate(button => button === document.activeElement), true);
    }
    const openNavigation = async (target, group) => {
      if (width < 700 && await navigation.getAttribute("aria-expanded") === "false") await navigation.click();
      if (group === "inventory") {
        if (await inventoryToggle.getAttribute("aria-expanded") === "false") await inventoryToggle.click();
      } else if (group) {
        const nav = page.getByRole("navigation", { name: t("Arbejdsområder", "Workspaces") });
        const summary = nav.locator("summary").filter({ hasText: group });
        if (!await summary.evaluate(element => element.parentElement.open)) await summary.click();
      }
      await target.click();
    };
    if(isoTest){
      await page.getByRole("button",{name:vm.name,exact:true}).first().click();
      const panel=page.getByRole("dialog",{name:vm.name});
      const help=panel.locator(".agent-help");
      await help.locator("summary").click();
      assert.match(await help.locator("code").innerText(),/sudo apt install -y qemu-guest-agent/);
      await help.locator("summary").click();
      const start=panel.getByRole("button",{name:t("Afslut installation og frakobl ISO","Finish Installation & Eject ISO")});
      const submit=async()=>{
        await start.click();
        await panel.getByRole("checkbox",{name:/operativsystemet|operating system/}).check();
        await panel.getByRole("button",{name:t("Frakobl ISO","Eject ISO"),exact:true}).click();
      };
      if(width>700){
        await submit();
        await panel.getByText(/låst DVD/).waitFor();
        await panel.getByRole("button",{name:"Tilbage til ISO"}).click();
      }
      await submit();
      await panel.getByText(/Afventer nyt inventar|Waiting for fresh host inventory/).waitFor();
      assert.equal(await start.count(),0);
      await panel.getByText(/tomt ISO-drev|empty ISO drive/).waitFor();
      assert.equal(await panel.getByText(/ubuntu\.iso|debian\.iso/).count(),0);
      assert.equal(ejectJobs.length,width>700?2:1);
      console.log("ISO_EJECT_CONFIRMED",language,width);
      return;
    }
    if (process.argv.includes("--switch-map")) {
      await page.getByRole("button", { name: t("Brugervejledning","User guide") }).click();
      const guide = page.locator("dialog.ug");
      await guide.getByText(t("CPU og hukommelse","CPU and memory"), { exact: true }).click();
      await guide.locator("input[type=range]").press("End");
      assert.equal(await guide.getByRole("meter").getAttribute("aria-valuenow"), "24");
      await page.keyboard.press("Escape");
      await openNavigation(page.getByRole("button", { name: t("Gæstenetværk","Guest networks"), exact: true }));
      const map = page.locator(".sm");
      await map.locator(".hardware").waitFor();
      await map.locator("[data-node=p1]").waitFor();
      assert.equal(await map.locator("[data-node=g20] small").innerText(),language==="en"?"Untagged LAN":"VLAN 20");
      if(width>700){
        const slider=map.getByRole("slider");
        await slider.press("Home");
        await map.locator(".numbers").getByText("1 Mbit/s",{exact:true}).first().waitFor();
        await slider.press("ArrowRight");
        assert.equal(await map.locator(".numbers strong").last().innerText(),"—");
        await map.getByRole("button",{name:t("Følg seneste","Follow latest")}).click();
        assert.equal(await slider.inputValue(),"2");
      }else assert.equal(await map.locator(".plot").count(),0);
      await page.getByRole("button",{name:t("Find på siden","Find on page")}).click();
      const find=page.locator("dialog.studio-index[open]");
      await find.getByRole("searchbox").fill("xxxxxxxxxxxx");
      await find.getByRole("status").waitFor();
      await find.getByRole("searchbox").fill("");
      await find.locator("section button").first().click();
      await find.waitFor({state:"hidden"});
      await map.locator("[data-node=switch]").click();
      assert.equal(await map.locator(".summary h3").innerText(),"Open vSwitch");
      const source = map.locator("[data-node^=vm]").filter({hasText:vm.name}).first();
      await source.click();
      assert.ok(await map.locator(".sm-scroll").evaluate(el=>el.scrollWidth<=el.clientWidth+1));
      if(process.env.BBHYPER_DESIGN_CAPTURE){
        await map.evaluate(el=>el.scrollIntoView({block:"center"}));
        await page.screenshot({path:process.env.BBHYPER_DESIGN_CAPTURE+"/studio-"+width+".png"});
      }
      const dest = map.locator("[data-node=g42]");
      const picker = map.getByRole("combobox");
      if (width > 700) await source.dragTo(dest);
      else await picker.selectOption("42");
      const preview = map.locator(".sm-preview");
      await preview.getByRole("button", { name: t("Annullér","Cancel") }).click();
      assert.equal(requests.length, 0);
      if(process.argv.includes("--extra-map")){
        const extra=map.locator("[data-node=vm1]");
        await extra.click();
        if(width>700)await extra.dragTo(dest);
        else await picker.selectOption("42");
        await preview.getByText(/VIF #1.*Services/).first().waitFor();
        assert.equal(requests.length,0);
        const change=page.waitForRequest(r=>r.method()==="PATCH"&&r.url().endsWith("/network-adapters"));
        await preview.getByRole("button",{name:t("Gem netkort","Save adapter")}).click();
        const payload=(await change).postDataJSON();
        assert.equal(payload.revision,gen("a"));
        assert.deepEqual(payload.adapters,[
          {slot:1,vlan:42,generation:secondary.generation,model:"e1000"},
          {slot:3,vlan:20,generation:primary.generation,model:"virtio-net-pci"}
        ]);
        console.log("STUDIO_EXTRA_MAP_OK",width);
        return;
      }
      await picker.selectOption("42");
      const sent = page.waitForRequest(r => r.method() === "PATCH" && r.url().endsWith("/configuration"));
      await preview.getByRole("button", { name: t("Gem netværk","Save network") }).click();
      const payload = (await sent).postDataJSON();
      assert.equal(payload.networkVlan, secondary.vlan);
      assert.equal(payload.networkGeneration, secondary.generation);
      assert.equal(payload.revision, gen("a"));
      console.log("BBHYPER_SWITCH_MAP_OK", language, width);
      return;
    }
    if (process.env.BBHYPER_DESIGN_CAPTURE) {
      await page.screenshot({path: process.env.BBHYPER_DESIGN_CAPTURE + "/oversigt-" + width + ".jpeg", type: "jpeg", quality: 81});
    }
    await page.getByRole("button", { name: vm.name, exact: true }).first().click();
    const dialog = page.getByRole("dialog", { name: vm.name });
    await dialog.getByText(host.name, { exact: false }).first().waitFor();
    if (process.env.BBHYPER_DESIGN_CAPTURE) {
      await page.screenshot({path: process.env.BBHYPER_DESIGN_CAPTURE + "/vm-" + width + ".jpeg", type: "jpeg", quality: 81});
    }
    await dialog.getByRole("tab", { name: t("Netværk", "Network"), exact: true }).click();
    const panel = dialog.getByRole("tabpanel");
    const row = slot => panel.getByRole("row").filter({ hasText: "VIF #" + slot });
    await row(0).getByText(t("Portgruppe utilgængelig", "Port group unavailable"), { exact: true }).waitFor();
    assert.equal(await row(0).getByText(primary.name, { exact: true }).count(), 0);

    const network = panel.getByRole("combobox", { name: t("Netværk", "Network"), exact: true });
    const saveNetwork = panel.getByRole("button", { name: t("Gem netværk", "Save network"), exact: true });
    if (internetSharing) {
      const label = t("Internetdeling (NAT)", "Internet sharing (NAT)");
      const internetShortcut = panel.getByRole("button", { name: t("Brug internetdeling (NAT)", "Use Internet sharing (NAT)"), exact: true });
      await internetShortcut.press("Enter");
      assert.equal(await network.inputValue(), String(nat.vlan));
      assert.equal(await network.evaluate(element => element === document.activeElement), true);
      assert.equal(requests.length, 0);
      await panel.getByText(t("Brug værtens internetforbindelse. Sæt IPv4 i gæsten til DHCP.",
        "Use the host’s Internet connection. Set IPv4 in the guest to DHCP."), { exact: true }).waitFor();
      await saveNetwork.click();
      const retry = panel.getByRole("button", { name: t("Prøv samme redigering igen", "Retry the same edit"), exact: true });
      await retry.waitFor();
      assert.equal(vm.networkVlan, primary.vlan);
      assert.equal(await row(0).getByText(label, { exact: true }).count(), 0);
      await retry.click();
      await row(0).getByText(label, { exact: true }).waitFor();
      assert.deepEqual(requests[1], requests[0]);
      assert.equal(requests[0].networkVlan, nat.vlan);
      assert.equal(requests[0].networkGeneration, nat.generation);
      assert.equal(requests[0].revision, gen("a"));
      assert.equal(await row(0).getByText("VLAN " + nat.vlan, { exact: true }).count(), 0);
      await panel.getByRole("button", { name: t("Skift netværk", "Change network"), exact: true }).press("Enter");
      await network.selectOption("0");
      await panel.getByRole("button", { name: t("Frakobl netværk", "Disconnect network"), exact: true }).click();
      await panel.getByText(t("Ingen virtuelle netkort er tilsluttet.", "No virtual network adapters are attached."), { exact: true }).waitFor();
      assert.equal(requests[2].networkVlan, 0);
      assert.equal(requests[2].revision, gen("2"));
      assert.equal(requests[2].networkGeneration, undefined);
      host.capabilities.portGroups = [primary, secondary];
      host.capabilities.guestInternetIssue = "missing_dependency";
      await page.reload();
      await page.getByRole("button", { name: vm.name, exact: true }).first().click();
      await dialog.getByRole("tab", { name: t("Netværk", "Network"), exact: true }).click();
      await panel.getByText(t("Kun internetdeling (NAT) kræver pakken slirp4netns. LAN kan bruges uden pakken.",
        "Only Internet sharing (NAT) requires slirp4netns. LAN works without this package."), { exact: true }).waitFor();
      assert.equal(await internetShortcut.count(), 0);

      canCreateRecovery = true;
      await page.goto(origin);
      const wizard = page.getByRole("region", { name: t("Opret virtuel maskine", "Create virtual machine") });
      const openWizard = async () => {
        await page.getByRole("button", { name: t("Opret VM", "Create VM"), exact: true }).first().click();
        await wizard.getByLabel(t("VM-navn", "VM name")).fill("Router LAN test");
        await wizard.getByRole("list", { name: t("Oprettelsestrin", "Creation steps") })
          .getByRole("button", { name: t("Netværk", "Networking"), exact: true }).click();
      };
      await openWizard();
      const vmNetwork = wizard.getByRole("combobox", { name: t("Netværk", "Network"), exact: true });
      const next = wizard.getByRole("button", { name: t("Næste", "Next"), exact: true });
      const lanChoice = wizard.getByRole("button", {name:t("Utagget LAN (routerens DHCP)", "Untagged LAN (router DHCP)"), exact:true});
      assert.equal(await lanChoice.getAttribute("aria-pressed"), "true");
      assert.equal(await vmNetwork.inputValue(), String(primary.vlan));
      assert.equal(await vmNetwork.locator("option:checked").textContent(), t("Utagget LAN (routerens DHCP)", "Untagged LAN (router DHCP)") + " · " + primary.name);
      await wizard.getByText(/slirp4netns/).waitFor();
      host.capabilities.portGroups.push(nat);
      delete host.capabilities.guestInternetIssue;
      await page.reload();
      await openWizard();
      assert.equal(await lanChoice.getAttribute("aria-pressed"), "true");
      assert.equal(await vmNetwork.inputValue(), String(primary.vlan));
      if (language === "en") await wizard.getByText("The LAN uplink is down.", { exact: false }).waitFor();
      await wizard.getByRole("button", { name: t("Brug internetdeling (NAT)", "Use Internet sharing (NAT)"), exact: true }).click();
      await next.click();
      await wizard.locator("h3:focus").waitFor();
      await wizard.getByRole("button", { name: t("Tilbage", "Back"), exact: true }).click();
      await wizard.locator("h3:focus").waitFor();
      assert.equal(await vmNetwork.inputValue(), String(nat.vlan));
      assert.equal(await lanChoice.getAttribute("aria-pressed"),"false");
      await lanChoice.click();
      assert.equal(await vmNetwork.inputValue(), String(primary.vlan));
      await vmNetwork.selectOption("0");
      await next.click();
      await wizard.locator("h3:focus").waitFor();
      await wizard.getByRole("button", { name: t("Tilbage", "Back"), exact: true }).click();
      await wizard.locator("h3:focus").waitFor();
      assert.equal(await vmNetwork.inputValue(), "0");
      await wizard.getByRole("button", { name: t("Luk", "Close"), exact: true }).press("Enter");
      await openWizard();
      assert.equal(await vmNetwork.inputValue(), String(primary.vlan));
      await next.click();
      await wizard.locator("h3:focus").filter({hasText:t("Gennemgang","Review")}).waitFor();
      await Promise.all([
        page.waitForResponse(response => response.request().method() === "POST" && response.url().endsWith("/vms")),
        wizard.getByRole("button", { name: t("Opret VM", "Create VM"), exact: true }).press("Enter"),
      ]);
      assert.equal(wizardRequest.networkVlan, primary.vlan);
      assert.equal(wizardRequest.networkGeneration, primary.generation);
      console.log("BBHYPER_ROUTER_LAN_BROWSER_OK", language, width);
      scopedBackup = true;
      canCreateRecovery = false;
      await page.reload();
      const service = page.getByRole("region",{name:t("Selvbetjening","Self-service")});
      await service.getByRole("textbox").fill("Lab01");
      await service.getByRole("button").click();
      await service.getByRole("status").waitFor();
      await service.getByText(t("Lab01 · I kø","Lab01 · Queued")).waitFor();
      if (!order.id || order.name !== "Lab01" || order.templateId !== "linux" || order.revision !== "approved" ||
          Object.keys(order).length !== 4 || !(await service.getByRole("button").isDisabled())) throw Error("self-service order or quota");
      const scopedNav = page.getByRole("navigation", { name: t("Arbejdsområder", "Workspaces") });
      await openNavigation(scopedNav.getByRole("button", { name: t("Backup og gendannelse", "Backup and recovery"), exact: true }), t("Drift", "Operations"));
      await page.getByText("Team A backup", {exact:true}).waitFor();
      assert.equal(await page.getByRole("button", {name:"Lab backup",exact:true}).count(),0);
      assert.equal(await page.getByRole("option", {name:/Team A/}).count(),1);
      console.log("BBHYPER_BACKUP_NAMESPACE_BROWSER_OK", language,width);
      assert.deepEqual(errors, []);
      console.log("BBHYPER_NAT_BROWSER_OK", language, width);
      return;
    }
    await panel.getByRole("button", { name: t("Skift netværk", "Change network"), exact: true }).press("Enter");
    assert.equal(await saveNetwork.isDisabled(), true);
    await network.selectOption({ label: "Production · VLAN 20" });
    await saveNetwork.click();
    await row(0).getByText(primary.name, { exact: true }).waitFor();
    assert.equal(requests[0].networkVlan, 20);
    assert.equal(requests[0].networkGeneration, gen("c"));
    assert.equal(requests[0].revision, gen("a"));

    const add = panel.getByRole("button", { name: t("Tilføj netkort", "Add adapter"), exact: true });
    await add.press("Enter");
    const editor = panel.getByRole("form", { name: t("Tilføj netkort", "Add adapter") + " · VIF #1" });
    const select = editor.getByRole("combobox", { name: t("Vælg netværk", "Select network") });
    await select.waitFor();
    assert.equal(await select.evaluate(element => element === document.activeElement), true);
    assert.equal(await editor.evaluate(element => element.nextElementSibling?.tagName), "TABLE");
    await editor.getByRole("button", { name: t("Annullér", "Cancel") }).press("Enter");
    await page.waitForFunction(label => document.activeElement?.textContent === label, t("Tilføj netkort", "Add adapter"));
    await add.press("Enter");
    await select.selectOption({ label: "Services · VLAN 42" });

    secondary.generation = gen("e");
    secondary.name = "Services replacement";
    await editor.getByText(t("Den valgte portgruppe er ændret eller fjernet. Vælg et netværk igen.",
      "The selected port group changed or was removed. Select a network again.")).waitFor({ timeout: 22_000 });
    const saveAdapter = editor.getByRole("button", { name: t("Tilslut netkort", "Attach adapter") });
    assert.equal(await saveAdapter.isDisabled(), true);
    assert.equal(requests.length, 1);
    await select.selectOption({ label: "Services replacement · VLAN 42" });
    await saveAdapter.click();
    await row(1).getByText("52:54:00:d6:03:93", { exact: true }).waitFor();
    assert.deepEqual(requests[1].adapters.map(({ slot, vlan, generation }) => ({ slot, vlan, generation })),
      [{ slot: 1, vlan: 42, generation: gen("e") }]);
    assert.equal(requests[1].revision, gen("1"));

    await panel.getByRole("button", { name: t("Klargør netkort under drift", "Enable live network attachment") }).click();
    await panel.getByRole("button", { name: t("Slå netkort under drift fra", "Disable live network attachment") }).waitFor();
    assert.equal(requests[2].enabled, true);
    assert.equal(requests[2].revision, gen("2"));

    Object.assign(vm, { status: "running", networkVlan: 0, networkGeneration: undefined, additionalNetworkAdapters: [] });
    await page.reload();
    await page.getByRole("button", { name: vm.name, exact: true }).first().click();
    await dialog.getByRole("tab", { name: t("Netværk", "Network"), exact: true }).click();
    const attachLive = panel.getByRole("button", { name: t("Tilslut netkort under drift", "Attach adapter live"), exact: true });
    for (const [slot, vlan, name, generation] of [
      [0, 20, "Production", gen("c")], [1, 42, "Services replacement", gen("e")],
    ]) {
      await attachLive.press("Enter");
      const liveEditor = panel.getByRole("form", { name: t("Tilslut netkort under drift", "Attach adapter live") + " · VIF #" + slot });
      assert.equal(await liveEditor.getByRole("combobox").count(), 1);
      await liveEditor.getByRole("combobox").selectOption({ label: name + " · VLAN " + vlan });
      await liveEditor.getByRole("button", { name: t("Tilslut netkort", "Attach adapter"), exact: true }).click();
      await row(slot).getByText(name, { exact: true }).waitFor();
      assert.deepEqual(requests[3 + slot].adapter, { slot, vlan, generation });
      assert.equal(requests[3 + slot].revision, gen(String(3 + slot)));
    }
    const table = panel.getByRole("group", { name: t("Virtuelle netkort", "Virtual network adapters") });
    assert.equal(await table.evaluate(element => element.scrollWidth <= element.clientWidth + 1), true);
    host.capabilities.vmGuestAgent = true;
    host.capabilities.vmObservedNetworkAddresses = true;
    vm.networkObservedIps = ["198.51.100.27", "2001:db8::27"];
    vm.additionalNetworkAdapters[0].observedIps = ["192.0.2.55"];
    await page.reload();
    await page.getByRole("button", { name: vm.name, exact: true }).first().click();
    await dialog.getByRole("tab", { name: t("Netværk", "Network"), exact: true }).click();
    await row(0).getByText("198.51.100.27", { exact: true }).waitFor();
    await row(0).getByText("2001:db8::27", { exact: true }).waitFor();
    await row(1).getByText("192.0.2.55", { exact: true }).waitFor();
    assert.equal(await row(1).getByText("198.51.100.27", { exact: true }).count(), 0);
    vm.guestAgentEnabled = true;
    await page.reload();
    await page.getByRole("button", { name: vm.name, exact: true }).first().click();
    await dialog.getByRole("tab", { name: t("Netværk", "Network"), exact: true }).click();
    await row(0).getByText("198.51.100.32/24", { exact: true }).waitFor();
    await panel.getByText(/9\.0\.0/).waitFor();
    assert.equal(await row(0).getByText("198.51.100.27", { exact: true }).count(), 0);
    await row(1).getByText("192.0.2.55", { exact: true }).waitFor();
    delete vm.guestAgentEnabled;
    delete vm.networkObservedIps;
    delete vm.additionalNetworkAdapters[0].observedIps;
    delete host.capabilities.vmGuestAgent;
    delete host.capabilities.vmObservedNetworkAddresses;
    vm.status = "stopped";
    await page.reload();
    await page.getByRole("button", { name: vm.name, exact: true }).first().click();
    await dialog.getByRole("tab", { name: t("Indstillinger", "Settings"), exact: true }).click();
    const maximum = t("Maksimalt antal vCPU ved næste start", "Maximum vCPUs at next start");
    await panel.getByRole("spinbutton", { name: maximum, exact: true }).fill("4");
    const saveCapacity = page.waitForResponse(response => response.url() === origin + endpoint + "/cpu-hotplug");
    await panel.getByRole("button", { name: t("Gem vCPU-reservation", "Save vCPU reservation"), exact: true }).click();
    assert.equal((await saveCapacity).request().postDataJSON().capacity, 4);
    assert.equal(requests[5].revision, gen("5"));

    vm.status = "running";
    vm.actualVcpus = 2;
    await page.reload();
    await page.getByRole("button", { name: vm.name, exact: true }).first().click();
    await dialog.getByRole("tab", { name: t("Indstillinger", "Settings"), exact: true }).click();
    const target = panel.getByRole("spinbutton", { name: t("Nyt antal vCPU’er", "New vCPU count"), exact: true });
    assert.equal(await target.getAttribute("min"), "3");
    assert.equal(await target.getAttribute("max"), "4");
    await target.fill("4");
    const addCPUs = page.waitForResponse(response => response.url() === origin + endpoint + "/cpu-hotplug");
    await panel.getByRole("button", { name: t("Tilføj vCPU’er", "Add vCPUs"), exact: true }).click();
    assert.equal((await addCPUs).request().postDataJSON().vcpus, 4);
    assert.equal(requests[6].revision, gen("6"));

    async function openSettings() {
      await page.reload();
      await page.getByRole("button", { name: vm.name, exact: true }).first().click();
      await dialog.getByRole("tab", { name: t("Indstillinger", "Settings"), exact: true }).press("Enter");
    }

    vm.status = "stopped";
    await openSettings();
    const ramLimit = panel.getByRole("spinbutton", { name: t("RAM-loft efter næste opstart (MiB)", "RAM limit after next boot (MiB)"), exact: true });
    await ramLimit.fill("2560");
    const ramEndpoint = origin + endpoint + "/memory-hotplug";
    const saveRAM = page.waitForResponse(response => response.url() === ramEndpoint);
    await panel.getByRole("button", { name: t("Gem RAM-loft", "Save RAM limit"), exact: true }).click();
    assert.equal((await saveRAM).status(), 202);
    assert.equal(requests[7].capacityMiB, 2560);
    assert.equal(requests[7].revision, gen("7"));

    vm.status = "running";
    await openSettings();
    const expand = panel.getByRole("button", { name: t("Udvid RAM", "Expand RAM"), exact: true });
    await panel.getByText(t("Værten har endnu ikke bekræftet den indstillede RAM. Se status under Opgaver.",
      "The host has yet to confirm the configured RAM. Check Tasks for the status."), { exact: true }).waitFor();
    assert.equal(await expand.count(), 0);

    vm.installedMemoryMiB = 2048;
    await openSettings();
    const ramTarget = panel.getByRole("spinbutton", { name: t("Ny samlet RAM (MiB)", "New total RAM (MiB)"), exact: true });
    assert.equal(await ramTarget.getAttribute("step"), "128");
    assert.equal(await ramTarget.getAttribute("max"), "2560");
    assert.equal(await panel.evaluate(element => element.scrollWidth <= element.clientWidth + 1), true);
    await ramTarget.fill("2304");
    await expand.press("Enter");
    const retry = panel.getByRole("button", { name: t("Prøv igen", "Retry"), exact: true });
    await retry.waitFor();
    const retryResult = page.waitForResponse(response => response.url() === ramEndpoint);
    await retry.click();
    assert.equal((await retryResult).status(), 202);
    assert.equal(requests[8].memoryMiB, 2304);
    assert.equal(requests[8].revision, gen("8"));
    assert.deepEqual(requests[9], requests[8]);
    await openSettings();
    assert.equal(await ramTarget.inputValue(), "2432");
    async function openStorage() {
      await page.reload();
      await page.getByRole("button", { name: vm.name, exact: true }).first().click();
      await dialog.getByRole("tab", { name: t("Lager", "Storage"), exact: true }).press("Enter");
    }
    const diskEndpoint = origin + endpoint + "/data-disks";
    const diskSection = panel.getByRole("region", { name: t("Virtuelle diske", "Virtual disks") });
    const newDiskSize = diskSection.getByRole("spinbutton", { name: t("Datadiskens kapacitet (GiB)", "Data disk capacity (GiB)"), exact: true });
    const prepareDisks = diskSection.getByRole("button", { name: t("Klargør live-tilslutning", "Prepare live attachment"), exact: true });
    const addDisk = diskSection.getByRole("button", { name: t("Tilføj datadisk", "Add data disk"), exact: true });
    vm.systemDiskBacking = { device: "/dev/xvdc2", disks: ["/dev/xvdc"] };
    await openStorage();
    const systemDisk = diskSection.getByRole("row").filter({ hasText: t("Systemdisk", "System disk") });
    await systemDisk.getByText("/dev/xvdc2", { exact: true }).waitFor();
    await systemDisk.getByText("/dev/xvdc", { exact: true }).waitFor();
    await diskSection.getByText(t("Stop VM’en for at klargøre live-tilslutning eller tilføje en datadisk.",
      "Stop the VM to prepare live attachment or add a data disk."), { exact: true }).waitFor();
    assert.equal(await addDisk.count(), 0);

    vm.status = "stopped";
    vm.ubuntuInstallPhase = "verified";
    await openStorage();
    const prepareResult = page.waitForResponse(response => response.url() === diskEndpoint);
    await prepareDisks.press("Enter");
    assert.equal((await prepareResult).status(), 202);
    assert.deepEqual(requests[10], { id: requests[10].id, revision: gen("a"), controller: true });

    await openStorage();
    await newDiskSize.fill("12");
    const addAtBoot = page.waitForResponse(response => response.url() === diskEndpoint);
    await addDisk.press("Enter");
    assert.equal((await addAtBoot).status(), 202);
    assert.deepEqual(requests[11], { id: requests[11].id, revision: gen("b"), diskGiB: 12 });
    await openStorage();
    const firstDisk = diskSection.getByRole("row").filter({ hasText: t("Datadisk", "Data disk") + " 1" });
    await firstDisk.getByText(t("Tilsluttes ved opstart", "Attaches at boot"), { exact: true }).waitFor();

    vm.status = "running";
    vm.dataDisks[0].attached = true;
    host.capabilities.vmDataStores = [{ id: diskRestoreStorageID, name: "Lab mount", freeBytes: 240 * 2 ** 30 }];
    await openStorage();
    await newDiskSize.fill("20");
    await diskSection.getByRole("combobox", { name: t("Lager til datadisk", "Data disk storage") }).selectOption(diskRestoreStorageID);
    await addDisk.press("Enter");
    const retryDisk = diskSection.getByRole("button", { name: t("Prøv samme anmodning igen", "Retry the same request"), exact: true });
    await retryDisk.waitFor();
    const diskResult = page.waitForResponse(response => response.url() === diskEndpoint);
    await retryDisk.press("Enter");
    assert.equal((await diskResult).status(), 202);
    assert.deepEqual(requests[12], { id: requests[12].id, revision: gen("c"), diskGiB: 20, storageId: diskRestoreStorageID });
    assert.deepEqual(requests[13], requests[12]);
    await openStorage();
    const secondDisk = diskSection.getByRole("row").filter({ hasText: t("Datadisk", "Data disk") + " 2" });
    await secondDisk.getByText(t("Tilsluttet", "Attached"), { exact: true }).waitFor();
    assert.equal(await secondDisk.getByText("20 GiB", { exact: true }).count(), 1);
    await secondDisk.getByText("Lab mount", { exact: true }).waitFor();
    await secondDisk.getByText("/dev/vdb", { exact: true }).waitFor();
    assert.equal(await panel.evaluate(element => element.scrollWidth <= element.clientWidth + 1), true);

    const growSecond = t("Udvid datadisk", "Extend data disk") + " 2";
    await secondDisk.getByRole("button", { name: growSecond, exact: true }).press("Enter");
    const growForm = diskSection.getByRole("form", { name: growSecond });
    await growForm.getByRole("spinbutton", { name: t("Ny størrelse (GiB)", "New size (GiB)") }).fill("24");
    const growButton = growForm.getByRole("button", { name: growSecond, exact: true });
    assert.equal(await growButton.isEnabled(), true);
    const resized = page.waitForResponse(response => response.url() === origin + endpoint + "/disk-resize");
    await growButton.press("Enter");
    assert.equal((await resized).status(), 202);
    assert.equal(diskResizeJob.request.dataDiskId, requests[12].id);
    assert.equal(vm.dataDisks[0].sizeGiB, 12);
    await openStorage();
    await secondDisk.getByText("24 GiB", { exact: true }).waitFor();

    const disconnect = secondDisk.getByRole("button", { name: t("Frakobl", "Disconnect"), exact: true });
    const reconnect = secondDisk.getByRole("button", { name: t("Tilslut igen", "Reconnect"), exact: true });
    assert.equal(await disconnect.count(), 0);
    vm.status = "stopped";
    for (const disk of vm.dataDisks) disk.attached = false;
    await openStorage();
    const disconnected = page.waitForResponse(response => response.url() === diskEndpoint);
    await disconnect.press("Enter");
    assert.equal((await disconnected).status(), 202);
    assert.deepEqual(requests[14].connection, { diskId: requests[12].id, action: "disconnect" });
    await openStorage();
    await secondDisk.getByText(t("Frakoblet", "Disconnected"), { exact: true }).waitFor();
    await secondDisk.getByText("Lab mount", { exact: true }).waitFor();
    const reconnected = page.waitForResponse(response => response.url() === diskEndpoint);
    await reconnect.press("Enter");
    assert.equal((await reconnected).status(), 202);
    assert.deepEqual(requests[15].connection, { diskId: requests[12].id, action: "connect" });
    await openStorage();
    await secondDisk.getByText(t("Tilsluttes ved opstart", "Attaches at boot"), { exact: true }).waitFor();

    diskTransferSource = { ...vm, id: "transfer-source", externalId: "9ed765a4-a1ab-4906-8fff-ae59249d0c29",
      name: "Disk donor", configurationRevision: gen("d"), dataDisks: [{ id: "1ce29135-670c-435b-a0a5-1806b0a23cd0",
        slot: 1, sizeGiB: 23, storageId: diskRestoreStorageID, disconnected: true }] };
    await openStorage();
    await diskSection.getByText(t("Tilslut eksisterende disk", "Attach existing disk"), { exact: true }).click();
    const sourceCard=diskSection.locator(".vm-data-disk-transfer .studio-source").filter({hasText:"Disk donor"});
    const receiver=diskSection.locator(".vm-data-disk-transfer .studio-target");
    if(width>700)await sourceCard.dragTo(receiver);
    else {await sourceCard.click();await receiver.click()}
    assert.equal(await diskSection.getByRole("combobox", { name: t("Kilde-VM og disk", "Source VM and disk") }).inputValue(),
      diskTransferSource.externalId + "/" + diskTransferSource.dataDisks[0].id);
    const queuedTransfer = page.waitForResponse(response => response.url() === diskEndpoint);
    await diskSection.getByRole("button", { name: t("Overdrag og tilslut", "Transfer and attach"), exact: true }).press("Enter");
    assert.equal((await queuedTransfer).status(), 202);
    const resumedTransfer = page.waitForResponse(response => response.url().endsWith("/resume-vm-data-disk-transfer"));
    await page.getByRole("button", { name: t("Genoptag diskoverdragelsen", "Resume disk transfer"), exact: true }).press("Enter");
    assert.equal((await resumedTransfer).status(), 204);
    await openStorage();
    const thirdDisk = diskSection.getByRole("row").filter({ hasText: t("Datadisk", "Data disk") + " 3" });
    await thirdDisk.getByText("23 GiB", { exact: true }).waitFor();
    await thirdDisk.getByText("Lab mount", { exact: true }).waitFor();
    assert.equal(diskTransferSource.dataDisks.length, 0);
    diskTransferSource = undefined;
    console.log("BBHYPER_VM_DATA_DISK_TRANSFER_BROWSER_OK", language, width);

    const deleteSecondName = t("Slet datadisk", "Delete data disk") + " 2";
    const deleteSecond = secondDisk.getByRole("button", { name: deleteSecondName, exact: true });
    assert.equal(await deleteSecond.count(), 0);
    canDeleteDataDisk = true;
    await openStorage();
    assert.equal(await deleteSecond.isDisabled(), true);
    const parkedForRemoval = page.waitForResponse(response => response.url() === diskEndpoint);
    await disconnect.press("Enter");
    assert.equal((await parkedForRemoval).status(), 202);
    await openStorage();
    await deleteSecond.press("Enter");
    const removeForm = diskSection.getByRole("form", { name: deleteSecondName });
    const diskRemovalConfirmation = removeForm.getByRole("textbox", { name: t("Skriv VM’ens navn for at bekræfte", "Enter the VM name to confirm") });
    const confirmDeletion = removeForm.getByRole("button", { name: t("Bekræft sletning", "Confirm deletion"), exact: true });
    await diskRemovalConfirmation.fill("Forkert VM");
    assert.equal(await confirmDeletion.isDisabled(), true);
    await diskRemovalConfirmation.fill(vm.name);
    const queuedRemoval = page.waitForResponse(response => response.url() === diskEndpoint);
    await confirmDeletion.press("Enter");
    assert.equal((await queuedRemoval).status(), 202);
    assert.equal(diskRemovalJob.request.dataDiskRemoval.diskId, requests[12].id);
    const resumedRemoval = page.waitForResponse(response => response.url().endsWith("/resume-vm-data-disk-removal"));
    await page.getByRole("button", { name: t("Genoptag sletning af datadisk", "Resume data disk deletion"), exact: true }).press("Enter");
    assert.equal((await resumedRemoval).status(), 204);
    await openStorage();
    await secondDisk.waitFor({ state: "hidden" });
    await firstDisk.getByText("12 GiB", { exact: true }).waitFor();
    await thirdDisk.getByText("23 GiB", { exact: true }).waitFor();
    canDeleteDataDisk = false;
    console.log("BBHYPER_VM_DATA_DISK_REMOVAL_BROWSER_OK", language, width);

    vm.clustered = true;
    await openStorage();
    await diskSection.getByText(t("Lokale datadiske kan tilføjes til VM’er med lokalt ejerskab.",
      "Local data disks can be added to VMs with local ownership."), { exact: true }).waitFor();
    assert.equal(await addDisk.count(), 0);
    canCreateRecovery = true;
    await page.reload();
    const storagePage = page.getByRole("navigation", { name: t("Arbejdsområder", "Workspaces") })
      .getByRole("button", { name: t("Lager", "Storage"), exact: true });
    const recoveryPage = page.getByRole("navigation", { name: t("Arbejdsområder", "Workspaces") })
      .getByRole("button", { name: t("Gendannelsescenter", "Recovery Center"), exact: true });
    if (language === "da") await openNavigation(storagePage, t("Infrastruktur", "Infrastructure"));
    else await openNavigation(recoveryPage, t("Drift", "Operations"));
    const recovery = page.getByRole("region", { name: t("VM-diske til gendannelse", "VM disks for recovery") });
    const scan = recovery.getByRole("button", { name: t("Find VM-diske", "Find VM disks"), exact: true });
    assert.equal(recoveryReads, 0);
    await scan.press("Enter");
    await recovery.getByRole("alert").waitFor();
    await scan.press("Enter");
    const retired = recovery.getByRole("row").filter({ hasText: "d1799ea2-7622-4c12-8795-5f5a92855fa7" });
    await retired.getByText(t("VM slettet", "VM deleted"), { exact: true }).waitFor();
    assert.equal(await retired.getByText("4 GiB", { exact: true }).count(), 1);
    assert.equal(await recovery.getByText(t("Kræver analyse", "Needs inspection"), { exact: true }).count(), 1);
    assert.equal(await recovery.getByRole("row").count(), 3);
    assert.equal(recoveryReads, 2);
    const inspect = recovery.getByRole("row").filter({ hasText: "b83ae630-9909-40d1-a2a8-919933f86457" })
      .getByRole("button", { name: t("Analysér disk", "Inspect disk"), exact: true });
    await inspect.press("Enter");
    const diagnostic = recovery.getByRole("region", { name: t("Diskdiagnostik", "Disk diagnostics") + " · disk.qcow2" });
    await diagnostic.getByText("base.qcow2", { exact: true }).waitFor();
    await diagnostic.getByText(t("Kræver en referencedisk", "Requires a backing image"), { exact: true }).waitFor();
    await diagnostic.getByRole("button", { name: t("Luk", "Close"), exact: true }).click();
    assert.equal(await inspect.evaluate(button => button === document.activeElement), true);
    const browse = retired.getByRole("button", { name: t("Gennemse filer", "Browse files"), exact: true });
    await browse.press("Enter");
    const files = recovery.getByRole("region", { name: t("Filer på", "Files on") + " disk.qcow2" });
    await files.getByRole("alert").waitFor();
    await files.getByRole("button", { name: t("Prøv igen", "Retry"), exact: true }).press("Enter");
    await files.getByRole("button", { name: "/dev/sda1 · ext4", exact: true }).press("Enter");
    await files.getByRole("button", { name: "dokumenter", exact: true }).press("Enter");
    await files.getByRole("button", { name: "�", exact: true }).press("Enter");
    await files.getByText(t("Almindelig fil", "Regular file"), { exact: false }).waitFor();
    await files.getByRole("button", { name: t("Klargør fil til download", "Prepare file for download"), exact: true }).press("Enter");
    const saved = page.waitForEvent("download");
    await files.getByRole("link", { name: t("Hent fil", "Download file"), exact: true }).press("Enter");
    const restoredFile = await saved;
    assert.equal(restoredFile.suggestedFilename(), "bevis.bin");
    assert.deepEqual(await readFile(await restoredFile.path()), recoveredBytes);
    await files.getByRole("button", { name: t("Næste side", "Next page"), exact: true }).press("Enter");
    await files.getByRole("button", { name: "sidste.txt", exact: true }).waitFor();
    await files.getByRole("button", { name: t("Forrige side", "Previous page"), exact: true }).press("Enter");
    await files.getByRole("button", { name: "�", exact: true }).waitFor();
    await files.getByRole("button", { name: t("Op ét niveau", "Parent folder"), exact: true }).press("Enter");
    await files.getByRole("button", { name: "dokumenter", exact: true }).waitFor();
    await files.getByRole("button", { name: t("Luk", "Close"), exact: true }).press("Enter");
    assert.equal(await browse.evaluate(button => button === document.activeElement), true);
    await retired.getByRole("button", { name: t("Analysér disk", "Inspect disk"), exact: true }).press("Enter");
    await diagnostic.getByText(t("Viser den gyldige GPT-reservetabel. Den primære tabel kunne ikke bekræftes.",
      "Showing the valid backup GPT. The primary table could not be verified."), { exact: true }).waitFor();
    await diagnostic.getByRole("row").filter({ hasText: "EFI" }).getByText("2048", { exact: true }).waitFor();
    await diagnostic.getByRole("button", { name: t("Luk", "Close"), exact: true }).click();
    const recover = retired.getByRole("button", { name: t("Gendan som ny VM", "Recover as a new VM"), exact: true });
    assert.equal(await recovery.getByRole("button", { name: t("Gendan som ny VM", "Recover as a new VM"), exact: true }).count(), 1);
    await recover.press("Enter");
    const restore = recovery.getByRole("form", { name: t("Gendan som ny VM", "Recover as a new VM") });
    await restore.getByLabel(t("Navn på ny VM", "New VM name")).fill("Recovered disk");
    await restore.getByLabel("Firmware").selectOption("uefi");
    await restore.getByRole("button", { name: t("Opret VM fra kopi", "Create VM from copy") }).click();
    const queuedRecovery = page.waitForResponse(response => response.url().endsWith("/disk-imports") && response.status() === 202);
    await restore.getByRole("button", { name: t("Prøv samme gendannelse igen", "Retry the same recovery") }).click();
    await queuedRecovery;
    await restore.waitFor({ state: "hidden" });
    assert.equal(recoveryRequests.length, 2);
    assert.deepEqual(recoveryRequests[0], recoveryRequests[1]);
    const { id: recoveryID, ...options } = recoveryRequests[1];
    assert.match(recoveryID, /^[a-f0-9-]{36}$/);
    assert.deepEqual(options, {
      name: "Recovered disk", vcpus: 2, memoryMiB: 2048, diskBus: "sata", guestFirmware: { mode: "uefi" },
      source: { name: "disk.qcow2", revision: gen("e"), virtualBytes: 2 ** 32,
        recovery: { vmId: "d1799ea2-7622-4c12-8795-5f5a92855fa7" } },
    });

    const backupNav = page.getByRole("navigation", { name: t("Arbejdsområder", "Workspaces") })
      .getByRole("button", { name: t("Backup og gendannelse", "Backup and recovery"), exact: true });
    const openPoint = async () => {
      await openNavigation(backupNav, t("Drift", "Operations"));
      await page.getByRole("button", { name: "Lab backup", exact: true }).click();
      await page.getByRole("button", { name: t("Åbn punkt", "Open recovery point"), exact: true }).press("Enter");
    };
    await openPoint();
    const backupPoints = page.getByRole("region", { name: t("Gendannelsespunkter", "Recovery points") });
    const browseBackup = backupPoints.getByRole("button", { name: t("Gennemse filer", "Browse files"), exact: true });
    await browseBackup.press("Enter");
    const backupFiles = backupPoints.getByRole("region", { name: t("Filer fra backup af", "Files from backup of") + " Backup VM" });
    await backupFiles.getByRole("button", { name: "/dev/sda1 · ext4", exact: true }).press("Enter");
    await backupFiles.getByRole("button", { name: "bevis.bin", exact: true }).press("Enter");
    await backupFiles.getByRole("button", { name: t("Klargør fil til download", "Prepare file for download"), exact: true }).press("Enter");
    const savedBackup = page.waitForEvent("download");
    await backupFiles.getByRole("link", { name: t("Hent fil", "Download file"), exact: true }).press("Enter");
    assert.deepEqual(await readFile(await (await savedBackup).path()), recoveredBytes);
    const diskSelect = backupPoints.getByRole("combobox", { name: t("Disk i backup", "Disk in backup") });
    await diskSelect.selectOption(dataDiskID);
    await backupFiles.getByRole("button", { name: "/dev/sda1 · ext4", exact: true }).waitFor();
    assert.equal(await backupFiles.getByRole("link", { name: t("Hent fil", "Download file"), exact: true }).count(), 0);
    await backupFiles.getByRole("button", { name: "/dev/sda1 · ext4", exact: true }).press("Enter");
    await backupFiles.getByRole("button", { name: "bevis.bin", exact: true }).press("Enter");
    await backupFiles.getByRole("button", { name: t("Klargør fil til download", "Prepare file for download"), exact: true }).press("Enter");
    const savedData = page.waitForEvent("download");
    await backupFiles.getByRole("link", { name: t("Hent fil", "Download file"), exact: true }).press("Enter");
    assert.deepEqual(await readFile(await (await savedData).path()), dataRecoveredBytes);
    assert.deepEqual(exportedBackupDisks, [undefined, dataDiskID]);
    await backupFiles.getByRole("button", { name: t("Luk", "Close"), exact: true }).press("Enter");
    assert.equal(await browseBackup.evaluate(button => button === document.activeElement), true);
    await browseBackup.press("Enter");
    await diskSelect.selectOption(dataDiskID);
    const mountButton = backupFiles.getByRole("button", { name: t("Montér skrivebeskyttet", "Mount read-only"), exact: true });
    await mountButton.click();
    await backupPoints.getByText(mountedPath, { exact: true }).waitFor();
    assert.equal(await mountButton.isDisabled(), true);
    await page.reload();
    await openPoint();
    await browseBackup.press("Enter");
    await backupPoints.getByText(mountedPath, { exact: true }).waitFor();
    await backupPoints.getByRole("button", { name: t("Afmontér backupdisk", "Unmount backup disk"), exact: true }).click();
    await backupPoints.getByText(mountedPath, { exact: true }).waitFor({ state: "hidden" });
    assert.equal(activeBackupMount, false);
    await backupFiles.getByRole("button", { name: t("Luk", "Close"), exact: true }).press("Enter");
    console.log("BBHYPER_BACKUP_MOUNT_PANEL_OK", language, width);

    const diskRestoreButton = backupPoints.getByRole("button", { name: t("Gendan disk", "Restore disk"), exact: true });
    await diskRestoreButton.press("Enter");
    const diskRestore = backupPoints.getByRole("region", { name: t("Diskgendannelse", "Disk recovery") });
    await diskRestore.getByRole("combobox", { name: t("Disk, der skal gendannes", "Disk to restore") }).selectOption(dataDiskID);
    const prepareDisk = diskRestore.getByRole("button", { name: t("Klargør QCOW2", "Prepare QCOW2"), exact: true });
    await prepareDisk.click();
    await diskRestore.getByRole("alert").waitFor();
    await prepareDisk.click();
    const completeDisk = diskRestore.getByRole("listitem").filter({ hasText: t("Datadisk", "Data disk") + " 2" });
    await completeDisk.getByText(/^restore-[a-f0-9-]{36}\.qcow2$/).waitFor();
    assert.equal(diskRestoreRequests.length, 2);
    assert.deepEqual(diskRestoreRequests[0], diskRestoreRequests[1]);
    const restoredDefaultPath = restoredDiskJob.result.diskName;
    await diskRestore.getByRole("combobox", { name: t("Destination", "Destination") }).selectOption(diskRestoreStorageID);
    await prepareDisk.press("Enter");
    const storedDisk = diskRestore.getByRole("listitem").filter({ hasText: diskStoragePath });
    await storedDisk.getByText(/^\/mnt\/bbhyper-backup-volumes\/ci-usb\/\.bbhyper-restored-disks\/restore-[a-f0-9-]{36}\.qcow2$/).waitFor();
    assert.equal(diskRestoreRequests.length, 3);
    assert.equal(await storedDisk.getByRole("button", { name: t("Åbn diskimport", "Open disk import") }).count(), 0);
    await completeDisk.filter({ hasText: restoredDefaultPath }).getByRole("button", { name: t("Åbn diskimport", "Open disk import") }).press("Enter");
    await page.locator('input[name="disk-file"]').waitFor();
    assert.equal(await page.locator('input[name="disk-file"]').inputValue(), restoredDiskJob.result.diskName);

    await openNavigation(backupNav, t("Drift", "Operations"));
    await page.getByRole("button", { name: "Lab SFTP", exact: true }).click();
    const offsite = page.getByRole("region", { name: t("SFTP-gendannelsespunkt", "SFTP recovery point") });
    await offsite.getByLabel(t("Gendannelsespunktets id", "Recovery point ID")).fill(offsitePointID);
    await offsite.getByLabel(t("Manifestets SHA-256", "Manifest SHA-256")).fill(gen("b"));
    await offsite.getByRole("button", { name: t("Gendan disk", "Restore disk"), exact: true }).press("Enter");
    const offsiteRecovery = offsite.getByRole("region", { name: t("Diskgendannelse", "Disk recovery") });
    const offsiteDisk = offsiteRecovery.getByRole("combobox", { name: t("Disk, der skal gendannes", "Disk to restore") });
    assert.deepEqual(await offsiteDisk.locator("option").evaluateAll(options => options.map(option => option.value)), [""]);
    await page.getByRole("button", { name: t("Kontrollér backup", "Verify backup"), exact: true }).press("Enter");
    await offsiteDisk.selectOption(dataDiskID);
    await offsiteRecovery.getByRole("button", { name: t("Klargør QCOW2", "Prepare QCOW2"), exact: true }).press("Enter");
    await offsiteRecovery.getByRole("listitem").filter({ hasText: t("Datadisk", "Data disk") + " 2" })
      .getByText(/^restore-[a-f0-9-]{36}\.qcow2$/).waitFor();
    assert.equal(restoredOffsite.request.pointId, offsitePointID);
    console.log(`BBHYPER_OFFSITE_DISK_RESTORE_PANEL_OK ${language} ${width}px`);
    await offsite.getByRole("button", { name: t("Gennemse filer", "Browse files"), exact: true }).press("Enter");
    const offsiteFiles = offsite.getByRole("region", { name: t("Filer fra offsite-backup", "Files from off-site backup") });
    const prepareFiles = offsiteFiles.getByRole("button", { name: t("Klargør filbrowser", "Prepare file browser"), exact: true });
    await prepareFiles.press("Enter");
    const offsiteDiskSelect = offsiteFiles.getByRole("combobox", { name: t("Disk i backup", "Disk in backup") });
    await offsiteDiskSelect.selectOption(dataDiskID);
    await offsiteFiles.getByRole("button", { name: "/dev/sda1 · ext4", exact: true }).press("Enter");
    await offsiteFiles.getByRole("button", { name: "bevis.bin", exact: true }).press("Enter");
    await offsiteFiles.getByRole("button", { name: t("Klargør fil til download", "Prepare file for download"), exact: true }).press("Enter");
    const savedOffsite = page.waitForEvent("download");
    await offsiteFiles.getByRole("link", { name: t("Hent fil", "Download file"), exact: true }).press("Enter");
    assert.deepEqual(await readFile(await (await savedOffsite).path()), dataRecoveredBytes);
    expiredOffsiteFiles = true;
    await offsiteDiskSelect.selectOption("");
    await prepareFiles.waitFor();
    assert.ok(await prepareFiles.isEnabled());
    console.log(`BBHYPER_OFFSITE_FILE_RECOVERY_PANEL_OK ${language} ${width}px`);
    const vmRestore = page.getByRole("region", { name: new RegExp(t("^(Gendan som ny VM|Gendan virtuel maskine)$", "^(Restore as new VM|Restore virtual machine)$")) });
    const dataStorage = vmRestore.getByRole("combobox", { name: t("Lager til datadiske", "Data disk storage") });
    await dataStorage.selectOption(diskRestoreStorageID);
    await vmRestore.getByLabel(t("Destinationsvært", "Destination host"), { exact: true }).selectOption("dr-host");
    const destinationRepository = vmRestore.getByLabel(t("Backup-lager på destinationsværten", "Backup repository on destination host"));
    await vmRestore.getByRole("button", { name: t("Tilslut samme backupmål", "Connect the same backup repository") }).press("Enter");
    assert.ok(await vmRestore.getByLabel(t("Destinationsvært", "Destination host"), { exact: true }).isDisabled());
    const fillSFTP = async form => {
      const hostField = form.getByLabel(t("Værtsnavn eller IP", "Hostname or IP"));
      assert.equal(await hostField.inputValue(), "");
      await hostField.fill("backup.example.test");
      await form.getByLabel(t("SFTP-brugernavn", "SFTP username")).fill("recovery");
      await form.getByLabel(t("Mappe på serveren", "Remote directory")).fill("/vault");
      await form.getByLabel(t("SFTP-adgangskode", "SFTP password")).fill("fixture-password");
      await form.getByRole("button", { name: t("Test forbindelse", "Test connection"), exact: true }).press("Enter");
      await form.getByText("SHA256:" + "A".repeat(43), { exact: true }).waitFor();
      await form.getByRole("button", { name: t("Godkend fingeraftryk og test", "Approve fingerprint and test"), exact: true }).press("Enter");
    };
    await page.waitForFunction(() => document.activeElement?.getAttribute("name") === "host");
    await fillSFTP(vmRestore);
    await vmRestore.getByLabel(t("Navn på backupmål", "Repository name")).fill("Recovery SFTP");
    await vmRestore.getByLabel(t("Privat age-gendannelsesnøgle", "Private age recovery identity")).fill("fixture-recovery-key");
    await vmRestore.getByRole("button", { name: t("Registrér backupmål", "Register repository"), exact: true }).press("Enter");
    await destinationRepository.getByRole("option", { name: "Recovery SFTP · SFTP" }).waitFor({ state: "attached" });
    assert.equal(await destinationRepository.inputValue(), sharedRepositoryID);
    assert.deepEqual(repositoryChecks, [destinationRepositoryPath + "/sftp/test", destinationRepositoryPath + "/sftp"]);
    const generation = "220/" + gen("e");
    await vmRestore.getByRole("textbox", { name: t("VM-navn", "VM name") }).fill("Recovered VM");
    const systemStorage = vmRestore.getByRole("combobox", { name: t("Lager til systemdisk", "System disk storage") });
    assert.equal(await systemStorage.inputValue(), "");
    await systemStorage.selectOption("18446744073709551614");
    assert.deepEqual(await dataStorage.locator("option").evaluateAll(options => options.map(option => option.value)), ["", restoreDataStorageID]);
    assert.equal(await dataStorage.inputValue(), "");
    await dataStorage.selectOption(restoreDataStorageID);
    await vmRestore.getByRole("combobox", { name: t("Destinationsnetværk", "Destination network"), exact: true }).selectOption(generation);
    await vmRestore.getByLabel(/VIF #1/).selectOption(generation);
    const restoreSubmit = vmRestore.getByRole("button", { name: t("Gendan VM", "Restore VM"), exact: true });
    await restoreSubmit.click();
    await vmRestore.getByText(t("Vælg lager til datadiskene igen.", "Select the data disk storage again."), {exact: true}).waitFor();
    assert.ok(await restoreSubmit.isDisabled());
    restoreDataStoreAvailable = true;
    await vmRestore.getByRole("button", { name: t("Opdatér lagre", "Refresh storage"), exact: true }).press("Enter");
    await dataStorage.selectOption(restoreDataStorageID);
    await restoreSubmit.press("Enter");
    await vmRestore.getByText(/^Recovered VM ·/).waitFor();
    await vmRestore.getByRole("cell", { name: /Recovered VM.*OpenZFS.*recovery-zfs.*Recovery data store/ }).waitFor();
    assert.ok(restoredAtDestination);
    console.log(`BBHYPER_CROSS_HOST_RESTORE_PANEL_OK ${language} ${width}px`);
    await vmRestore.getByLabel(t("Gendannelsestype", "Restore type")).selectOption("replace");
    const replaceSubmit = vmRestore.getByRole("button", { name: t("Overskriv og gendan", "Replace and restore") });
    assert.ok(await replaceSubmit.isDisabled());
    const replacementSelect = vmRestore.getByLabel(t("Destinations-VM", "Destination VM"), { exact: true });
    const firstRevision = replacementVMID + "/" + replacementRevision;
    await replacementSelect.selectOption(firstRevision);
    await vmRestore.getByText(t("Datadiske beholder lagerplaceringen for deres SCSI-plads. Nye pladser bruger værtens lokale lager.",
      "Data disks keep the storage assigned to their SCSI slot. New slots use local host storage."), {exact: true}).waitFor();
    assert.equal(await vmRestore.getByRole("combobox", { name: t("Lager til datadiske", "Data disk storage") }).count(), 0);
    const confirmation = vmRestore.getByLabel(t("Bekræft VM-navn", "Confirm VM name"));
    await confirmation.fill("Wrong VM");
    assert.ok(await replaceSubmit.isDisabled());
    await confirmation.fill("Existing VM");
    await replaceSubmit.click();
    await vmRestore.getByText(t("Vælg destinations-VM’en igen.", "Select the destination VM again.")).waitFor();
    assert.ok(await replaceSubmit.isDisabled());
    await replacementSelect.selectOption(replacementVMID + "/" + replacementRevision);
    await confirmation.fill("Existing VM");
    await replaceSubmit.click();
    await vmRestore.getByRole("button", { name: t("Genoptag gendannelse", "Resume restore") }).click();
    await vmRestore.getByRole("cell", { name: /Existing VM/ }).waitFor();
    console.log("BBHYPER_APPROVED_REPLACEMENT_PANEL_OK", language, width);
    const repositorySection = page.getByRole("region", { name: t("Backupmål", "Backup repositories"), exact: true });
    await repositorySection.getByText(t("Backupmålets id", "Backup repository ID"), { exact: true }).press("Enter");
    assert.equal(await repositorySection.getByLabel(t("Backupmålets id", "Backup repository ID")).inputValue(), sharedRepositoryID);
    await repositorySection.getByRole("button", { name: t("Tilføj backupmål", "Add backup repository") }).press("Enter");
    await repositorySection.getByLabel(t("Type af backupmål", "Repository type")).selectOption("sftp");
    const connectByID = repositorySection.getByRole("button", { name: t("Tilknyt med backupmål-id", "Connect by repository ID"), exact: true });
    assert.equal(await connectByID.count(), 1);
    await connectByID.press("Enter");
    assert.equal(await repositorySection.locator('input[name="repositoryId"]').count(), 1);
    await repositorySection.locator('input[name="repositoryId"]').fill(sharedRepositoryID.toUpperCase());
    await fillSFTP(repositorySection);
    await repositorySection.getByRole("button", { name: t("Registrér backupmål", "Register repository"), exact: true }).waitFor();
    assert.equal(repositoryChecks.at(-1), repositoryPath + "/sftp/test");
    await repositorySection.getByRole("button", { name: t("Annullér", "Cancel"), exact: true }).press("Enter");
    console.log(`BBHYPER_REUSE_BACKUP_REPOSITORY_PANEL_OK ${language} ${width}px`);

    host.capabilities.isoImport = true;
    host.capabilities.isoUrl = true;
    await page.reload();
    await page.getByRole("button", { name: t("Opret VM", "Create VM"), exact: true }).click();
    const wizard = page.getByRole("region", { name: t("Opret virtuel maskine", "Create virtual machine") });
    const steps = wizard.getByRole("list", { name: t("Oprettelsestrin", "Creation steps") });
    const next = wizard.getByRole("button", { name: t("Næste", "Next"), exact: true });
    const name = wizard.getByLabel(t("VM-navn", "VM name"));
    await next.press("Enter");
    await page.waitForFunction(() => document.activeElement?.getAttribute("name") === "name");
    await name.fill("Guided VM");
    // The title receives focus on the next animation frame. Wait for that
    // transition before interacting with another field, especially on mobile.
    async function wizardStep(title, button = next) {
      await button.press("Enter");
      const heading = wizard.getByRole("heading", { name: title, exact: true });
      await heading.waitFor();
      await page.waitForFunction(text => document.activeElement?.tagName === "H3" &&
        document.activeElement.textContent === text, title);
    }
    const mediaTitle = t("Installationsmedie", "Installation media");
    const computeTitle = t("Beregning", "Compute");
    await wizardStep(mediaTitle);
    await wizard.locator('select[name="iso"]').selectOption("url:");
    const isoURL = "https://download.example.test/installer.iso";
    await wizard.getByLabel(t("ISO’ens HTTPS-adresse", "ISO HTTPS URL")).fill(isoURL);
    await wizardStep(computeTitle);
    await wizard.getByLabel("vCPU", { exact: true }).fill("4");
    await wizardStep(mediaTitle, wizard.getByRole("button", { name: t("Tilbage", "Back"), exact: true }));
    assert.equal(await wizard.getByLabel(t("ISO’ens HTTPS-adresse", "ISO HTTPS URL")).inputValue(), isoURL);
    await wizardStep(computeTitle);
    await wizardStep(t("Lager", "Storage"));
    await wizardStep(t("Netværk", "Networking"));
    await wizard.getByRole("combobox", { name: t("Netværk", "Network"), exact: true }).selectOption("20");
    await wizardStep(t("Gennemgang", "Review"));
    // Wait for React to publish the review panel before checking its step.
    await wizard.getByText(t("BBHyper henter den valgte ISO.", "BBHyper downloads the selected ISO."), {exact: false}).waitFor();
    assert.equal(await steps.getByRole("button", { name: t("Gennemgang", "Review") }).getAttribute("aria-current"), "step");
    if (process.env.BBHYPER_DESIGN_CAPTURE) {
      await page.screenshot({path: process.env.BBHYPER_DESIGN_CAPTURE + "/guide-" + width + ".jpeg", type: "jpeg", quality: 72});
    }
    const submitWizard = wizard.getByRole("button", { name: t("Opret VM", "Create VM"), exact: true });
    assert.equal(await submitWizard.isEnabled(), true);
    await Promise.all([
      page.waitForResponse(response => response.request().method() === "POST" && response.url().endsWith("/vms")),
      submitWizard.click(),
    ]);
    assert.equal(wizardRequest.name, "Guided VM");
    assert.equal(wizardRequest.vcpus, 4);
    assert.equal(wizardRequest.networkVlan, 20);
    assert.equal(wizardRequest.networkGeneration, primary.generation);
    assert.equal(wizardRequest.isoUrl.url, isoURL);
    assert.equal(wizardRequest.start, true);
    console.log(`BBHYPER_DESIGN_WIZARD_OK ${language} ${width}px`);

    host.capabilities.vmFilesystemSnapshots = true;
    const openSnapshotTab = async () => {
      await page.getByRole("button", { name: vm.name, exact: true }).first().click();
      await dialog.getByRole("tab", { name: "Snapshots", exact: true }).press("Enter");
    };
    await page.reload();
    await openSnapshotTab();
    const snapshotTab = dialog.getByRole("tabpanel");
    const generations = snapshotTab.getByRole("region", { name: t("Snapshotgenerationer", "Snapshot generations"), exact: true });
    const refreshGenerations = generations.getByRole("button", { name: t("Opdatér generationer", "Refresh generations") });
    const restoreSnapshot = generations.getByRole("button", { name: t("Gendan som ny VM", "Restore as new VM") });
    await generations.getByRole("alert").waitFor();
    await refreshGenerations.press("Enter");
    const selectedGeneration = generations.getByRole("button", { name: /Retained generation/ });
    await selectedGeneration.press("Enter");
    await selectedGeneration.getByText(t("Lokalt på værten", "Local to the host"), { exact: true }).waitFor();
    // The disk-transfer fixture still has data disks. Even a legacy catalog
    // advertising restore support must not offer a system-only restore.
    assert(vm.dataDisks?.length);
    await generations.getByText(/VM’en har ekstra datadiske|This VM has additional data disks/).waitFor();
    assert.equal(await generations.getByRole("radio").count(), 0);
    assert.equal(await restoreSnapshot.count(), 0);
    console.log("SNAPSHOT_SOURCE_DATA_DISKS_BLOCKED", language, width);
    // Switch the simulated inventory to a system-only source for both
    // successful restore flows, retaining the running-source check.
    vm.dataDisks = [];
    await page.reload();
    await openSnapshotTab();
    await selectedGeneration.press("Enter");
    await generations.getByText(t("Stop kilde-VM’en før gendannelse.", "Stop the source VM before restoring."), {exact: true}).waitFor();
    assert.equal(await restoreSnapshot.count(), 0);
    snapshotSourceState = "stopped";
    await refreshGenerations.press("Enter");
    await restoreSnapshot.waitFor();
    assert.equal(await selectedGeneration.getAttribute("aria-pressed"), "true");
    assert.equal(await restoreSnapshot.isDisabled(), true);
    assert.equal(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth + 1), true);
    const existing = generations.getByRole("radio",{name:/Denne VM|This VM/});
    await existing.check();
    const overwrite=generations.getByRole("button",{name:t("Gendan denne VM","Restore this VM"),exact:true});
    const confirmInput=generations.getByLabel(/Skriv VM-navnet|Enter VM name/);
    await confirmInput.fill("wrong");
    assert(await overwrite.isDisabled());
    await confirmInput.fill(vm.name);
    assert(await overwrite.isEnabled());
    await generations.getByRole("button",{name:/Latest generation/}).click();
    assert(await overwrite.isDisabled());
    await selectedGeneration.press("Enter");
    assert.equal(await confirmInput.inputValue(),"");
    if (language==="en") {
      await confirmInput.fill(vm.name);
      await Promise.all([
        page.waitForResponse(response => response.request().method()==="POST" && response.url().endsWith("/"+snapshots[1].id+"/restores")),
        overwrite.click(),
      ]);
      assert.equal(snapshotRestore.request.replaceVmId,vm.externalId);
      assert.equal(snapshotRestore.request.confirmName,vm.name);
      assert.notEqual(snapshotRestore.id,vm.externalId);
      await page.reload();
      await openSnapshotTab();
      await selectedGeneration.press("Enter");
    } else await generations.getByRole("radio",{name:/Ny VM|New VM/}).check();
    await generations.getByLabel(t("Navn på ny VM", "New VM name")).fill("VM restored from selected snapshot");
    if (process.env.BBHYPER_DESIGN_CAPTURE) {
      await page.screenshot({path: process.env.BBHYPER_DESIGN_CAPTURE + "/snapshots-" + width + ".jpeg", type: "jpeg", quality: 81});
    }
    await Promise.all([
      page.waitForResponse(response => response.request().method() === "POST" && response.url().endsWith("/" + snapshots[1].id + "/restores")),
      restoreSnapshot.click(),
    ]);
    assert.equal(snapshotRestore.request.generationId, snapshots[1].id);
    assert.equal(snapshotRestore.request.sourceRevision, revisionForSnapshot);
    assert.equal(snapshotRestore.request.name, "VM restored from selected snapshot");
    console.log("BBHYPER_VM_SNAPSHOTS_WORKSPACE_OK", language, width);

    canCreateRecovery = false;
    await page.reload();
    await openNavigation(storagePage, t("Infrastruktur", "Infrastructure"));
    await scan.click();
    await recovery.getByText("4 GiB", { exact: true }).waitFor();
    assert.equal(await recover.count(), 0);
    assert.equal(await inspect.count(), 1);
    assert.equal(await browse.count(), 1);
    canReadRecoveryDisks = false;
    await page.reload();
    await openNavigation(storagePage, t("Infrastruktur", "Infrastructure"));
    await page.getByRole("heading", { name: t("Lager", "Storage"), exact: true }).waitFor();
    assert.equal(await recovery.count(), 0);
    await openPoint();
    assert.equal(await browseBackup.count(), 0);
    assert.equal(await diskRestoreButton.count(), 0);
    await page.reload();
    await openSnapshotTab();
    await selectedGeneration.press("Enter");
    await generations.getByRole("heading", { name: "Retained generation", exact: true }).waitFor();
    assert.equal(await restoreSnapshot.count(), 0);
    assert.equal(await snapshotTab.getByRole("button", { name: t("Redigér plan", "Edit schedule") }).count(), 0);

    await page.reload();
    const workspaceNav = page.getByRole("navigation", { name: t("Arbejdsområder", "Workspaces") });
    const tree = page.getByRole("navigation", { name: t("Ressourcetræ", "Resource tree") });
    await openNavigation(tree.getByRole("button", {name: t("Alle datacentre", "All datacenters"), exact: true}), "inventory");
    await page.getByRole("heading", { name: t("Infrastrukturtopologi", "Infrastructure topology") }).waitFor();
    await page.getByRole("button", { name: t("Se vært ", "View host ") + host.name, exact: true }).click();
    await page.getByRole("heading", { name: host.name, level: 1, exact: true }).waitFor();
    assert.equal(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth + 1), true);
    await openNavigation(workspaceNav.getByRole("button", { name: t("Virtuelle maskiner", "Virtual machines"), exact: true }));
    const vmInventory = page.getByRole("region", { name: t("VM-inventar", "VM inventory") });
    const inventoryVM = vmInventory.getByRole("button", { name: vm.name + " " + t("Virtuel maskine", "Virtual machine"), exact: true });
    await inventoryVM.waitFor();
    const vmSearch = vmInventory.getByRole("searchbox", { name: t("Søg i VM’er", "Search VMs") });
    await vmSearch.fill("not-an-inventory-item");
    assert.equal(await inventoryVM.count(), 0);
    await vmSearch.fill(host.name);
    await inventoryVM.waitFor();
    const accountNav = workspaceNav.getByRole("button", { name: t("Brugere og rettigheder", "Users and permissions"), exact: true, includeHidden: true });
    assert.equal(await accountNav.count(), 0);
    assert.equal(await workspaceNav.locator("summary").filter({ hasText: t("Administration", "Administration") }).count(), 0);
    if (process.env.BBHYPER_DESIGN_CAPTURE) {
      await page.screenshot({path: process.env.BBHYPER_DESIGN_CAPTURE + "/inventar-" + width + ".jpeg", type: "jpeg", quality: 81});
    }

    directoryAccess = "manage";
    await page.reload();
    await openNavigation(accountNav, t("Administration", "Administration"));
    const createUser = page.getByRole("button", { name: t("Opret bruger", "Create user"), exact: true });
    await createUser.click();
    const createForm = page.getByRole("region", { name: t("Opret bruger", "Create user") });
    await createForm.getByLabel(t("Brugernavn", "Username")).fill("test-operator");
    await createForm.getByLabel(t("Adgangskode", "Password")).fill("fixture-password");
    await createForm.getByLabel(t("Organisationsrolle", "Organization role")).selectOption("super-admin");
    await createForm.getByRole("button", { name: t("Gem bruger", "Save user") }).click();
    const userList = page.getByRole("region", { name: t("Lokale brugere", "Local users") });
    const accessMap=userList.locator(".studio-explorer");
    await accessMap.locator("summary").click();
    await accessMap.getByRole("searchbox").fill("test-operator");
    await accessMap.locator(".studio-detail").getByText("test-operator",{exact:true}).first().waitFor();
    await accessMap.locator("summary").click();
    await userList.getByRole("searchbox", { name: t("Søg i brugere", "Search users") }).fill("operator");
    await userList.getByRole("button", { name: "test-operator" }).click();
    const details = page.getByRole("complementary", { name: t("Brugerdetaljer", "User details") });
    await details.getByRole("button", { name: t("Skift rolle", "Change role") }).click();
    await details.getByLabel(t("Organisationsrolle", "Organization role")).selectOption("auditor");
    await details.getByRole("button", { name: t("Gem rolle", "Save role") }).click();
    await details.getByText("Auditor", {exact: true}).waitFor();
    await details.getByRole("button", { name: t("Deaktivér", "Deactivate") }).click();
    await details.getByRole("button", { name: t("Bekræft deaktivering", "Confirm deactivation") }).click();
    await details.getByText(t("Deaktiveret", "Disabled"), {exact: true}).waitFor();
    if (process.env.BBHYPER_DESIGN_CAPTURE) {
      await page.screenshot({path: process.env.BBHYPER_DESIGN_CAPTURE + "/brugere-" + width + ".jpeg", type: "jpeg", quality: 81});
    }
    await page.getByRole("button", { name: t("Roller", "Roles"), exact: true }).click();
    const createRole = page.getByRole("button", { name: t("Opret rolle", "Create role"), exact: true });
    await createRole.click();
    const roleEditor = page.getByRole("complementary", { name: t("Rediger rolle", "Edit role") });
    await roleEditor.getByLabel(t("Rollenavn", "Role name")).fill("Lab inventory");
    const readInventory = roleEditor.getByRole("checkbox", { name: "inventory.read", exact: true });
    await readInventory.check();
    await roleEditor.getByRole("button", { name: t("Gem rolle", "Save role") }).click();
    await page.getByRole("button", { name: "Lab inventory", exact: true }).click();
    const roleDetails = page.getByRole("complementary", { name: t("Rolledetaljer", "Role details") });
    await roleDetails.getByText("inventory.read", {exact: true}).waitFor();
    await roleDetails.getByRole("button", { name: t("Rediger rolle", "Edit role") }).click();
    await readInventory.uncheck();
    await roleEditor.getByRole("button", { name: t("Gem rolle", "Save role") }).click();
    await roleDetails.getByText(t("Ingen rettigheder er valgt.", "No permissions are selected.")).waitFor();
    await roleDetails.getByRole("button", { name: t("Slet rolle", "Delete role"), exact: true }).click();
    await roleDetails.getByRole("button", { name: t("Bekræft sletning af rollen", "Confirm role deletion") }).click();
    await page.getByRole("button", { name: "Lab inventory", exact: true }).waitFor({ state: "detached" });
    directoryAccess = "read";
    await page.reload();
    await openNavigation(accountNav, t("Administration", "Administration"));
    await userList.getByRole("button", { name: "test-operator" }).click();
    assert.equal(await createUser.count(), 0);
    assert.equal(await details.getByRole("button", { name: t("Skift rolle", "Change role") }).count(), 0);
    await page.getByRole("button", { name: t("Roller", "Roles"), exact: true }).click();
    assert.equal(await createRole.count(), 0);
    await page.getByRole("button", { name: "Auditor", exact: true }).click();
    await page.getByRole("complementary", { name: t("Rolledetaljer", "Role details") }).getByText("users.read", {exact: true}).waitFor();
    assert.equal(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth + 1), true);

    host.capabilities.guestLANUplink = untaggedUplink;
    await page.reload();
    await openNavigation(workspaceNav.getByRole("button", { name: t("Gæstenetværk", "Guest networks"), exact: true }));
    const networkSections = page.getByRole("tablist", { name: t("Netværksafsnit", "Networking sections") });
    const uplinksTab = networkSections.getByRole("tab", { name: t("Fysiske uplinks", "Physical uplinks") });
    await uplinksTab.press("Enter");
    assert.equal(await uplinksTab.getAttribute("aria-selected"), "true");
    const uplinkPanel = page.getByRole("tabpanel", { name: t("Fysiske uplinks", "Physical uplinks") });
    await uplinkPanel.getByRole("button", { name: t("Vis uplink", "Show uplink") + " eth1" }).waitFor();
    await uplinkPanel.getByRole("button", { name: t("Tilføj uplink", "Add uplink"), exact: true }).click();
    const portPicker = uplinkPanel.getByLabel(t("Ledig uplinkport", "Available uplink port"));
    assert.deepEqual(await portPicker.locator("option").evaluateAll(options => options.map(option => option.value)), ["", "eth2"]);
    await portPicker.selectOption("eth2");
    if (untaggedUplink) {
      const mode = uplinkPanel.getByRole("combobox", { name: t("Forbindelse til fysisk netværk", "Physical network connection") });
      assert.equal(await mode.inputValue(), "access");
    }
    await uplinkPanel.locator(".guest-uplink-groups summary").click();
    const vlanCard=uplinkPanel.locator(".studio-source").filter({hasText:"VLAN 42"});
    const portCard=uplinkPanel.locator(".studio-target").filter({hasText:"eth2"});
    if(width>700)await vlanCard.dragTo(portCard);
    else {await vlanCard.click();await portCard.click()}
    const vlanChoice=uplinkPanel.getByRole(untaggedUplink ? "radio" : "checkbox", { name: secondary.name + " (VLAN 42)" });
    assert.ok(await vlanChoice.isChecked());
    if(!untaggedUplink){
      await vlanCard.click();
      await uplinkPanel.locator(".studio-target").last().click();
      assert.ok(!await vlanChoice.isChecked());
      await vlanChoice.check();
    }
    await uplinkPanel.getByRole("button", { name: t("Forhåndsvis", "Preview"), exact: true }).click();
    await uplinkPanel.getByRole("button", { name: t("Godkend ændring", "Approve change"), exact: true }).click();
    await page.getByRole("button", { name: t("Tilbage", "Back"), exact: true }).click();
    await uplinkPanel.getByRole("button", { name: t("Vis uplink", "Show uplink") + " eth2" }).waitFor();
    console.log("BBHYPER_ADD_UPLINK_BROWSER_OK", language, width);

    {
      const mirrorTabName = t("Portspegling", "Port mirroring");
      assert.equal(await networkSections.getByRole("tab", { name: mirrorTabName }).count(), 0);
      mirrorAccess = true;
      host.capabilities.portMirroring = true;
      await page.reload();
      await openNavigation(workspaceNav.getByRole("button", { name: t("Gæstenetværk", "Guest networks"), exact: true }));
      await networkSections.getByRole("tab", { name: mirrorTabName }).press("Enter");
      const mirror = page.getByRole("region", { name: mirrorTabName });
      const source = mirror.getByRole("combobox", { name: t("Kildens netkort", "Source adapter") });
      const analyzer = mirror.getByRole("combobox", { name: t("Analysemaskinens netkort", "Analysis VM adapter") });
      assert.equal(await analyzer.isDisabled(), true);
      await source.selectOption(mirrorSource.externalId + "/0");
      assert.equal(await analyzer.getByRole("option", { name: /Traffic source/ }).count(), 0);
      await analyzer.selectOption(mirrorAnalyzer.externalId + "/2");
      await mirror.getByRole("button", { name: t("Forhåndsvis", "Preview"), exact: true }).press("Enter");
      await mirror.locator("dd").getByText("Traffic analyzer · VIF #2 · VLAN 42", { exact: true }).waitFor();
      await mirror.getByRole("button", { name: t("Start spejling", "Start mirror"), exact: true }).press("Enter");
      const mirrorRow = mirror.getByRole("row").filter({ hasText: "Traffic analyzer · VIF #2" });
      await mirrorRow.waitFor();
      await mirrorRow.getByRole("button", { name: t("Stop spejling", "Stop mirror"), exact: true }).press("Enter");
      await mirror.getByText(t("Ingen aktive portspejlinger på værten.", "No active port mirrors on the host."), { exact: true }).waitFor();
      assert.equal(activeMirrors.length, 0);
      mirrorAccess = false;
      console.log("BBHYPER_PORT_MIRROR_BROWSER_OK", language, width);
    }

    const bell = page.getByRole("button", { name: new RegExp("^" + t("Notifikationscenter", "Notification center")) });
    const notificationPanel = page.getByRole("region", { name: t("Notifikationscenter", "Notification center") });
    await bell.getByText("2", { exact: true }).waitFor();
    assert.equal(await bell.locator("[data-critical]").getAttribute("data-critical"), "true");
    await bell.press("Enter");
    await notificationPanel.waitFor();
    await notificationPanel.getByRole("button", { name: new RegExp("^" + t("Kvittér", "Acknowledge") + ".*Lab host") }).press("Enter");
    await bell.getByText("1", { exact: true }).waitFor();
    await notificationPanel.getByText(t("Kvitteret", "Acknowledged"), { exact: false }).waitFor();
    assert.equal(await bell.locator("[data-critical]").getAttribute("data-critical"), "false");
    await page.keyboard.press("Escape");
    await notificationPanel.waitFor({ state: "hidden" });
    assert.equal(await bell.evaluate(button => button === document.activeElement), true);
    canAcknowledge = false;
    await page.reload();
    await bell.getByText("1", { exact: true }).waitFor();
    await bell.click();
    await notificationPanel.getByText("Lab storage", { exact: false }).waitFor();
    assert.equal(await notificationPanel.getByRole("button", { name: new RegExp("^" + t("Kvittér", "Acknowledge")) }).count(), 0);
    await notificationPanel.getByRole("button", { name: t("Luk", "Close"), exact: true }).click();
    console.log("BBHYPER_NOTIFICATION_CENTER_OK", language, width);

    visibleJobs = [
      { id: "fixture-edit", hostId: host.id, kind: "vm.edit", request: { vmId: vm.externalId, name: vm.name },
        status: "completed", createdAt: "2026-12-01T10:00:00Z", startedAt: "2026-12-01T10:01:00Z", finishedAt: "2026-12-01T10:01:03Z" },
      { id: "fixture-download", hostId: host.id, kind: "iso.download", request: { name: "setup.iso" },
        status: "running", createdAt: "2026-12-01T10:01:00Z", startedAt: "2026-12-01T10:01:30Z", progress: { bytes: 42, total: 100 } },
    ];
    await openNavigation(workspaceNav.getByRole("button", { name: new RegExp("^" + t("Opgaver", "Jobs")) }));
    await page.getByRole("cell", { name: "00:00:03", exact: true }).waitFor();
    const finishedJob = page.getByRole("row").filter({ hasText: "00:00:03" });
    assert.equal(await finishedJob.getByRole("progressbar", { name: t("Fremdrift", "Progress") }).getAttribute("value"), "100");
    await page.getByText("42 %", { exact: true }).waitFor();
    if (width < 700) await navigation.click();
    await workspaceNav.getByText("(1)", { exact: true }).waitFor();
    if (width < 700) await navigation.click();
    const shutdown = { id: "fixture-shutdown", hostId: host.id, kind: "vm.power", request: { vmId: vm.externalId, action: "shutdown" },
      status: "running", createdAt: "2026-12-01T10:02:00Z", startedAt: "2026-12-01T10:02:00Z" };
    visibleJobs.push(shutdown);
    const shutdownRow = page.getByRole("row").filter({ hasText: t("Luk gæsten ned", "Shut down guest") });
    for (const [phase, label] of [
      ["vm_shutdown_dispatching", t("Kontakter værten", "Contacting host")],
      ["vm_shutdown_accepted", t("Værten behandler anmodningen", "Host is processing the request")],
      ["vm_shutdown_requested", t("Afventer at gæsten lukker ned", "Waiting for the guest to shut down")],
    ]) {
      shutdown.phase = phase;
      await shutdownRow.getByText(label, { exact: true }).waitFor();
      assert.equal(await shutdownRow.getByRole("progressbar").getAttribute("value"), null);
    }
    shutdown.status = "completed";
    await shutdownRow.getByText("100 %", { exact: true }).waitFor();
    if (process.env.BBHYPER_DESIGN_CAPTURE) {
      await page.screenshot({path: process.env.BBHYPER_DESIGN_CAPTURE + "/opgaver-" + width + ".jpeg", type: "jpeg", quality: 81});
    }
    longInventory = true;
    await page.reload();
    await openNavigation(tree.getByRole("button", { name: "Tree guest 13", exact: true }), "inventory");
    await page.getByRole("dialog", { name: "Tree guest 13" }).waitFor();
    console.log("BBHYPER_DESIGN_INVENTORY_ACCOUNTS_OK", language, width);
    assert.deepEqual(errors, []);
    console.log(`BBHYPER_BACKUP_FILE_PANEL_OK ${language} ${width}px`);
    console.log(`BBHYPER_BACKUP_DISK_RESTORE_PANEL_OK ${language} ${width}px`);
    console.log(`BBHYPER_RECOVERY_PANEL_OK ${language} ${width}px`);
    console.log(`BBHYPER_VM_NETWORK_BROWSER_OK ${language} ${width}px`);
  } finally {
    await context.close();
  }
}

(async () => {
  const server = createServer((request, response) => {
    let contents;
    if (request.url === "/api/v1/recovery-files/" + fileID) contents = recoveredBytes;
    if (request.url === "/api/v1/recovery-files/" + dataFileID) contents = dataRecoveredBytes;
    if (request.method !== "GET" || !contents) {
      response.writeHead(404).end();
      return;
    }
    response.writeHead(200, {
      "Content-Type": "application/octet-stream", "Content-Disposition": "attachment; filename=bevis.bin",
      "Content-Length": contents.length,
    }).end(contents);
  });
  server.listen(0, "127.0.0.1");
  await once(server, "listening");
  origin = "http://127.0.0.1:" + server.address().port;
  try {
    const browser = await chromium.launch({ executablePath: process.env.BBHYPER_CHROME, args: ["--no-sandbox"] });
    try {
      if (!process.argv.includes("--lan")) await Promise.all([check(browser, "da", 1440), check(browser, "en", 390)]);
      await Promise.all([check(browser, "da", 1440, true), check(browser, "en", 390, true)]);
    } finally {
      await browser.close();
    }
  } finally {
    server.close();
  }
})().catch(error => {
  console.error(error);
  process.exitCode = 1;
});
