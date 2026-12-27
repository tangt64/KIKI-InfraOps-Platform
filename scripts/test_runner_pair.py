"""Linux Podman QA for the local Go preview. No VM or external inventory."""
import argparse
import pathlib
import secrets
import subprocess
import tempfile
import time

APP = "kiki-ops-go-preview-app"


def pod(*args):
    return subprocess.check_output(
        ["podman", "--cgroup-manager=cgroupfs", *args], text=True
    ).strip()


def run(minutes=0):
    lifetime = minutes*60 + 660
    peers = []
    image = pod("inspect", "-f", "{{.Image}}", APP)
    remote = "/tmp/pair-" + secrets.token_hex(8)
    with tempfile.TemporaryDirectory() as folder:
        root = pathlib.Path(folder)
        for binary, package in [("test", "./cmd/server"), ("agent", "./cmd/runner-agent"), ("worker", "./cmd/remote-run")]:
            args = ["test", "-c"] if binary == "test" else ["build"]
            subprocess.run(["env", "CGO_ENABLED=0", "go", *args, "-o", root / binary, package], check=True)
        control = root / "controller"
        control.mkdir()
        subprocess.run(["ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-f", control / "client"], check=True)
        config, known = "", ""
        try:
            for code in ("A", "B"):
                peer = pod("run", "--pull=never", "-d", "--pod", "kiki-ops-go-preview",
                           "--entrypoint", "sleep", image, str(lifetime))
                peers.append(peer)
                for src, dst in [(root/"worker","kiki-remote-run"), (root/"agent","agent"),
                                 (root/"test","pair"), (control/"client.pub","client.pub")]:
                    pod("cp", str(src), peer + ":/tmp/" + dst)
                hosts = root / "hosts.yml"
                hosts.write_text("all:\n  children:\n    web:\n      hosts:\n        local:\n          ansible_connection: local\n")
                pod("cp",str(hosts),peer+":/tmp/hosts.yml")
                pod("exec",peer,"ssh-keygen","-q","-t","ed25519","-N","","-f","/tmp/host")
                pod("exec","-d","-e","KIKI_PAIR_FIXTURE=1",peer,"/tmp/pair","-test.run","^TestIsolatedPeer$",f"-test.timeout={lifetime}s")
                for _ in range(40):
                    if pod("exec",peer,"sh","-c","test -s /tmp/endpoint && echo ready || true"):
                        break
                    time.sleep(.1)
                port = int(pod("exec",peer,"cat","/tmp/endpoint").split(":")[1])
                known += f"[127.0.0.1]:{port} " + pod("exec",peer,"cat","/tmp/host.pub") + "\n"
                config += f"Host pair-{code.lower()}\n HostName 127.0.0.1\n Port {port}\n User pair\n IdentitiesOnly yes\n IdentityFile {remote}/client\n UserKnownHostsFile {remote}/known\n"
                sample = pod("exec","-e","KIKI_RUNNER_POOL=pair","-e","KIKI_RUNNER_NAME=PAIR_"+code,peer,"/tmp/agent","--snapshot")
                (control/("PAIR_"+code)).write_text(sample)
            (control/"config").write_text(config)
            (control/"known").write_text(known)
            pod("cp",str(control),APP+":"+remote)
            pod("cp",str(root/"test"),APP+":"+remote+"/test")
            script = """import os
os.environ['KIKI_TEST_POSTGRES_URL']=os.environ['DATABASE_URL']
os.execl(os.environ['KIKI_TEST_PAIR']+'/test','test','-test.run','^TestNativeWorkflow$/^two_SSH_peers$','-test.v','-test.timeout=500s')"""
            started = time.monotonic()
            cycle = 0
            while cycle == 0 or time.monotonic()-started < minutes*60:
                cycle += 1
                print("cycle",cycle,"elapsed",round(time.monotonic()-started),flush=True)
                pod("exec",peers[0],"touch","/tmp/reset-next")
                result = subprocess.run(["podman","--cgroup-manager=cgroupfs","exec","-w","/app/web/templates","-e","KIKI_PAIR_RESET=1","-e","KIKI_TEST_PAIR="+remote,APP,"python","-c",script],text=True,stdout=subprocess.PIPE)
                print(result.stdout,flush=True)
                result.check_returncode()
                assert "PASS: TestNativeWorkflow/two_SSH_peers" in result.stdout
                print("completed",cycle,"elapsed",round(time.monotonic()-started),flush=True)
        finally:
            for peer in peers:
                pod("rm","-f",peer)
            pod("exec",APP,"python","-c","import pathlib,sys,shutil; p=pathlib.Path(sys.argv[1]); p.is_dir() and shutil.rmtree(p)",remote)


if __name__ == "__main__":
    parser = argparse.ArgumentParser()
    parser.add_argument("--minutes", type=int, choices=range(0, 1441), metavar="0..1440", default=0)
    run(parser.parse_args().minutes)
