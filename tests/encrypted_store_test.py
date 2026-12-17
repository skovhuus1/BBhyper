"""Run only on the disposable CI runner with device mapper."""
import base64, http.server, json, os, secrets, ssl, subprocess, sys, tempfile, threading, uuid
from pathlib import Path
sys.path.insert(0,str(Path(__file__).resolve().parents[1]/"backend/cmd/bbhyper-compute"))
import encrypted_store as store

assert os.geteuid()==0 and os.environ.get("BBHYPER_TEST_ENCRYPTED")=="1"
os.umask(0o077)
ident=str(uuid.uuid4())
keys={v:secrets.token_bytes(32) for v in (1,2,3)}
token=secrets.token_hex(24)
class Provider(http.server.BaseHTTPRequestHandler):
    def log_message(self,*_): pass
    def do_GET(self):
        if self.headers.get("X-Vault-Token")!=token:
            self.send_error(403)
            return
        for v,key in keys.items():
            if self.path==f"/v1/secret/data/bbhyper/{ident}?version={v}":
                body=json.dumps({"data":{"data":{"key":base64.b64encode(key).decode()},"metadata":{"version":v}}}).encode()
                self.send_response(200)
                self.end_headers()
                self.wfile.write(body)
                return
        self.send_error(404)

with tempfile.TemporaryDirectory() as work:
    os.chdir(work)
    store.ROOT=Path(work)/"images"
    store.PROVIDER=Path(work)/"provider.json"
    store.run("openssl","req","-newkey","ec","-pkeyopt","ec_paramgen_curve:prime256v1","-x509","-nodes","-subj","/CN=localhost","-addext","subjectAltName=IP:127.0.0.1","-out","ca.pem","-keyout","key.pem")
    tls=ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
    tls.load_cert_chain("ca.pem","key.pem")
    srv=http.server.HTTPServer(("127.0.0.1",0),Provider)
    srv.socket=tls.wrap_socket(srv.socket,server_side=True)
    threading.Thread(target=srv.serve_forever,daemon=True).start()
    def configure(t):
        store.persist(store.PROVIDER,dict(token=t,ca=work+"/ca.pem",endpoint=f"https://127.0.0.1:{srv.server_port}/v1/secret/data/bbhyper"))
    configure(token)
    def action(op,v=0,size=0):
        return store.operate(op,ident,v,size)
    def inventory():
        items=json.loads(store.run(sys.argv[1],"backup","restore-data-stores"))
        return next(x["id"] for x in items if x["name"]=="sealed-"+ident)
    mount=store.VOLUMES/("sealed-"+ident)
    image=store.ROOT/ident/"volume.luks"
    try:
        rename=os.rename
        def fail_before_publish(src,dst):
            if dst==image: raise InterruptedError()
            return rename(src,dst)
        os.rename=fail_before_publish
        try:
            action("create",1,1)
            raise AssertionError("missing pre-publication interruption")
        except InterruptedError:
            pass
        finally:
            os.rename=rename
        staged,=image.parent.glob("unpublished-*.luks")
        assert not image.exists()
        staged_inode=staged.stat().st_ino
        original=store.persist
        def fail_after_publish(path,meta):
            if path.name=="state.json": raise InterruptedError()
            original(path,meta)
        store.persist=fail_after_publish
        try:
            action("create",1,1)
            raise AssertionError("missing creation interruption")
        except InterruptedError:
            pass
        store.persist=original
        inode=image.stat().st_ino
        assert inode==staged_inode and not staged.exists()
        assert action("create",1,1)["mounted"] and image.stat().st_ino==inode
        initial=inventory()
        # The minimal appliance may use a real block node rather than a symlink.
        direct=Path(work)/"mapper-node"
        source=Path("/dev/mapper")/("sealed-"+ident)
        import stat
        os.mknod(direct,stat.S_IFBLK|0o600,source.stat().st_rdev)
        try:
            store.verify_mapping(direct,ident,image,formatted=False)
        finally:
            direct.unlink()
        disk=mount/"guest.qcow2"
        store.run("qemu-img","create","-f","qcow2",disk,"48M")
        store.run("qemu-io","-f","qcow2","-c","write -P 126 2M 1M",disk)
        assert action("create",1,1)["mounted"] and image.stat().st_ino==inode
        try:
            action("create",1,2)
            raise AssertionError("accepted different volume size")
        except ValueError:
            pass
        assert not action("close")["mounted"]
        configure("denied")
        try:
            action("open")
            raise AssertionError("access without provider approval")
        except ValueError:
            assert not disk.exists()
        configure(token)
        assert not store.accepts(image,keys[3],0)
        assert action("rotate",2)["version"]==2
        assert not store.accepts(image,keys[1],1)
        assert action("open")["mounted"]
        assert inventory()==initial
        store.run("qemu-io","-f","qcow2","-c","read -P 126 2M 1M",disk)
        action("close")
        original=store.persist
        def interrupt(path,meta):
            if meta["version"]==3: raise InterruptedError()
            original(path,meta)
        store.persist=interrupt
        try:
            action("rotate",3)
            raise AssertionError("missing interruption")
        except InterruptedError:
            pass
        store.persist=original
        assert action("rotate",3)["version"]==3
        assert action("open")["mounted"] and inventory()==initial
        store.run("qemu-io","-f","qcow2","-c","read -P 126 2M 1M",disk)
        action("close")
        print("BBHYPER_ENCRYPTED_STORE_REOPEN_OK")
    finally:
        if (store.ROOT/ident/"state.json").exists(): action("close")
        if mount.exists(): mount.rmdir()
        srv.shutdown()
        srv.server_close()
