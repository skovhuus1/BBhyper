import concurrent.futures, io, os, sys, tempfile, time, unittest, uuid
from pathlib import Path
from unittest.mock import patch
sys.path.insert(0,str(Path(__file__).resolve().parents[1]/"backend/cmd/bbhyper-compute"))
import data_services as ds

class TestServices(unittest.TestCase):
    def setUp(self):
        tmp=tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        ds.BASE=Path(tmp.name)
        self.limits=dict(jobs=2,bytes=4*ds.CHUNK,ops=100,job_bytes=3*ds.CHUNK,job_ops=10)
        self.volumes={label:ds.BASE/label for label in ["a","b","c"]}
        for root in self.volumes.values():
            root.mkdir()
        self.cfg=dict(name="daily",volume_bytes=ds.CHUNK)
    def test_media(self):
        with patch.object(ds,"media_paths",return_value=self.volumes),ds.Budget("daily","a",self.limits).acquire() as budget:
            data=os.urandom(ds.CHUNK+319)
            entry=ds.archive(self.cfg,str(uuid.uuid4()),"0"*64,io.BytesIO(data),budget)
            target=io.BytesIO()
            ds.replay(self.cfg,entry,target,budget)
            self.assertEqual(target.getvalue(),data)
            ds.save(ds.BASE/"catalog/daily/next",entry["next"])
            following=ds.archive(self.cfg,str(uuid.uuid4()),"1"*64,io.BytesIO(data),budget)
            self.assertEqual([v["label"] for v in following["volumes"]],["c","a"])
            (self.volumes["b"]/(entry["set"]+".bbh")).write_bytes(b"x"*319)
            with self.assertRaises(ValueError):
                ds.replay(self.cfg,entry,io.BytesIO(),budget)
    def test_slots(self):
        with ds.Budget("daily","a",self.limits).acquire(),ds.Budget("daily","b",self.limits).acquire():
            with self.assertRaises(ValueError):
                with ds.Budget("daily","c",self.limits).acquire():
                    self.fail()
        def copy(job):
            with ds.Budget("daily",job,self.limits).acquire() as budget:
                start=time.monotonic()
                for _ in range(4):
                    budget.pace(ds.CHUNK)
                self.assertGreaterEqual(time.monotonic()-start,0.99)
        start=time.monotonic()
        with concurrent.futures.ThreadPoolExecutor(2) as pool:
            list(pool.map(copy,"ab"))
        self.assertGreaterEqual(time.monotonic()-start,1.74)
        with ds.Budget("daily","d",self.limits).acquire() as budget:
            start=time.monotonic()
            for _ in range(5):
                budget.pace(1)
            self.assertGreaterEqual(time.monotonic()-start,0.39)

if __name__=="__main__":
    unittest.main()
