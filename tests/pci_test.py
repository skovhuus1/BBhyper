import json, tempfile,sys,unittest,uuid
from pathlib import Path
from unittest.mock import patch
from types import SimpleNamespace
sys.path.insert(0,str(Path(__file__).resolve().parents[1]/"backend/cmd/bbhyper-compute"))
import pci

class Assignment(unittest.TestCase):
    def setUp(self):
        tmp=tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        root=Path(tmp.name)
        for key in ["BASE","DEV","UNITS","PCI","MDEV","GROUPS","VMS","RUNTIME"]:
            directory=root/key
            directory.mkdir()
            setattr(pci,key,directory)
        (pci.DEV/"bbhyper-vfio").mkdir()
        self.pf=pci.PCI/"0000:01:00.0"
        self.pf.mkdir()
        (self.pf/"vendor").write_text("0x1234")
        (self.pf/"device").write_text("0x0001")
        (root/"vfio-pci").mkdir()
        self.driver=root/"vfio-pci"

    def group(self,device,n):
        group=pci.GROUPS/str(n)
        (group/"devices").mkdir(parents=True)
        (device/"iommu_group").symlink_to(group)
        (group/"devices"/device.name).symlink_to(device)
        return group

    @patch("pci.subprocess.run")
    @patch("pci.subprocess.check_output",return_value="inactive")
    def test_isolated_vfs(self,query,run):
        records=[]
        for i in [1,2]:
            vf=pci.PCI/("0000:01:00."+str(i))
            vf.mkdir()
            (vf/"class").write_text("0x020000")
            (vf/"physfn").symlink_to(self.pf)
            (vf/"driver").symlink_to(self.driver)
            (self.pf/("virtfn"+str(i-1))).symlink_to(vf)
            self.group(vf,i)
            vm=str(uuid.uuid4())
            (pci.VMS/(vm+".json")).write_text(json.dumps({"id":vm}))
            args=SimpleNamespace(vm=vm,kind="vf",device=vf.name,action="attach")
            pci.handle(args)
            records.append(args)
            self.assertIn(f"DeviceAllow=/dev/vfio/{i} rw",pci.settings(vm,pci.identify("vf",vf.name)))
        first,second=records
        second.action="detach"
        pci.handle(second)
        second.action="attach";second.device=first.device
        with self.assertRaises(ValueError): pci.handle(second)
        first.action="detach";pci.handle(first)
        pci.handle(second)
        (pci.GROUPS/"1/devices/extra").touch()
        with self.assertRaises(ValueError): pci.identify("vf",first.device)
        query.return_value="active"
        second.action="detach"
        with self.assertRaises(ValueError): pci.handle(second)

    @patch("pci.subprocess.run")
    def test_vf_rollback(self,run):
        (self.pf/"class").write_text("0x020000")
        (self.pf/"iommu_group").mkdir()
        for field,value in (("sriov_totalvfs","4"),("sriov_numvfs","0"),("sriov_drivers_autoprobe","1")):
            (self.pf/field).write_text(value)
        vf=pci.PCI/"0000:01:00.1"
        vf.mkdir()
        (vf/"physfn").symlink_to(self.pf)
        (self.pf/"virtfn0").symlink_to(vf)
        with self.assertRaises((ValueError,FileNotFoundError)): pci.create_vfs(self.pf.name,1)
        self.assertEqual(pci.read(self.pf/"sriov_numvfs"),"0")
        self.assertEqual(pci.read(self.pf/"sriov_drivers_autoprobe"),"1")

    def test_remove_vfs_requires_matching_unreserved_batch(self):
        (self.pf/"sriov_numvfs").write_text("1")
        vf=pci.PCI/"0000:01:00.1"
        vf.mkdir()
        (vf/"class").write_text("0x020000")
        (vf/"driver").symlink_to(self.driver)
        (vf/"physfn").symlink_to(self.pf)
        (self.pf/"virtfn0").symlink_to(vf)
        self.group(vf,2)
        with self.assertRaises(FileNotFoundError): pci.remove_vfs(self.pf.name)
        record=pci.identify("vf",vf.name)
        (pci.BASE/"vfs").mkdir()
        (pci.BASE/"vfs"/self.pf.name).write_text(json.dumps([record]))
        reservation=pci.BASE/"guest.json"
        reservation.write_text(json.dumps(record))
        with self.assertRaises(ValueError): pci.remove_vfs(self.pf.name)
        reservation.unlink()
        (self.pf/"device").write_text("0xffff")
        with self.assertRaises(ValueError): pci.remove_vfs(self.pf.name)
        self.assertEqual(pci.read(self.pf/"sriov_numvfs"),"1")
        (self.pf/"device").write_text("0x0001")
        pci.remove_vfs(self.pf.name)
        self.assertEqual(pci.read(self.pf/"sriov_numvfs"),"0")

    def test_display(self):
        (self.pf/"class").write_text("0x030000")
        (self.pf/"driver").symlink_to(self.driver)
        self.group(self.pf,5)
        self.assertEqual(pci.identify("gpu",self.pf.name)["group"],5)
        display=pci.identify("gpu",self.pf.name)
        vm=str(uuid.uuid4())
        pci.guard_display(vm,display,claim=True)
        pci.exclusive(vm,display)
        with self.assertRaises(ValueError): pci.exclusive(str(uuid.uuid4()),display)
        (self.pf/"boot_vga").write_text("1")
        with self.assertRaises(ValueError): pci.identify("gpu",self.pf.name)
        device=self.pf/str(uuid.uuid4())
        device.mkdir()
        (pci.MDEV/device.name).symlink_to(device)
        (device/"mdev_type").mkdir()
        (device/"mdev_type/device_api").write_text("vfio-pci")
        self.group(device,6)
        self.assertEqual(pci.identify("vgpu",device.name)["group"],6)

        profile=self.pf/"mdev_supported_types"/"mdev_type"
        profile.parent.mkdir()
        profile.symlink_to(device/"mdev_type")
        (profile/"available_instances").write_text("1")
        (pci.MDEV/device.name).unlink()
        write=Path.write_text
        def emulate(path,data,*args,**kw):
            if path==profile/"create":
                self.assertEqual(data,device.name)
                (pci.MDEV/device.name).symlink_to(device)
            if path==pci.MDEV/device.name/"remove":
                (pci.MDEV/device.name).unlink()
                return 1
            return write(path,data,*args,**kw)
        with patch.object(Path,"write_text",emulate):
            record=pci.create_vgpu(self.pf.name,profile.name,device.name)
            self.assertEqual(pci.create_vgpu(self.pf.name,profile.name,device.name),record)
            reservation=pci.BASE/"guest.json"
            reservation.write_text(json.dumps(record))
            with self.assertRaises(ValueError): pci.remove_vgpu(device.name)
            reservation.unlink()
            pci.remove_vgpu(device.name)
            self.assertFalse((pci.MDEV/device.name).exists())

if __name__=="__main__":unittest.main()
