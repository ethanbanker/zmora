#!/usr/bin/env python3
"""Several machines, on a real second one. Everything goes through one SSH forward,
so no port has to be opened there, and cutting it is a real loss of connection.
A scripted model; the commands, the encryption and the machines are real. What it
makes on the other machine is one new folder, removed at the end.

Usage: far.py ADDRESS -- ssh [OPTIONS] USER@HOST     ADDRESS is the other machine's own"""
import json, os, re, shutil, signal, socket, subprocess, sys, tempfile, time

ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
BIN = os.path.join(ROOT, "bin", "zmora")
if len(sys.argv) < 5 or sys.argv[2] != "--":
    raise SystemExit(__doc__)
ADDR, SSH = sys.argv[1], sys.argv[3:]
D = tempfile.mkdtemp(prefix="far.")
DATA, LOCAL, FORWARD, FAR = os.path.join(D, "data"), 7794, 7795, 7711
bad, made = [], {}


def there(script):
    p = subprocess.run([*SSH, "bash", "-s"], input=script, capture_output=True, text=True, timeout=120)
    if p.returncode:
        raise SystemExit(f"on the other machine: {p.stdout}{p.stderr}")
    return p.stdout.strip()


def z(*args, ok=True, text=None):
    p = subprocess.run([BIN, *args, "--data", DATA], input=text, capture_output=True, text=True, timeout=120)
    if ok and p.returncode:
        raise SystemExit(f"zmora {' '.join(args)}: {p.stdout}{p.stderr}")
    return p.stdout + p.stderr


def until(what, f, limit=60):
    end = time.time() + limit
    while time.time() < end:
        v = f()
        if v:
            return v
        time.sleep(0.2)
    raise SystemExit(f"waited {limit} s for: {what}\n" + z("task", "list", ok=False) + z("hands", ok=False))


def check(name, good, seen=""):
    print("PASS" if good else "FAIL", name, "" if good else f"\n     {seen}", flush=True)
    if not good:
        bad.append(name)


def forward():
    made["ssh"] = subprocess.Popen([SSH[0], "-N", "-o", "ExitOnForwardFailure=yes", "-L", f"127.0.0.1:{FORWARD}:{ADDR}:{FAR}", *SSH[1:]], stdin=subprocess.DEVNULL)
    def up():
        with socket.socket() as s:
            return s.connect_ex(("127.0.0.1", FORWARD)) == 0
    until("the forward", up, 20)


def cut(name):
    made[name].kill()
    made[name].wait()


def daemon():
    made["daemon"] = subprocess.Popen([BIN, "daemon", "--data", DATA, "--hand", f"http://127.0.0.1:{LOCAL}", "--hand-token-file", os.path.join(D, "hand", "token"), "--fake-model"], stdout=subprocess.DEVNULL)
    until("the daemon", lambda: subprocess.run([BIN, "recovery", "--data", DATA], capture_output=True).returncode == 0, 30)


def hand():
    """Starts the hand there and returns the line to join it with."""
    return there(f"cd {F}; rm -f state/join-line; setsid nohup ./zmora hand --dir {F}/state --work {F}/work --addr {ADDR}:{FAR} --name far >>log 2>&1 </dev/null & echo $! >{F}/pid\n"
                 f"for i in $(seq 100); do ss -ltn | grep -q ':{FAR} ' && break; sleep 0.1; done; sleep 0.5; cat {F}/state/join-line 2>/dev/null || true")


def task(name, command):
    turns = [dict(action=dict(kind="tool", tool="shell", input=dict(command=command))),
             dict(action=dict(kind="complete", summary="ran", evidence=dict(command="x", result="ran"), artifacts=[name]))]
    return z("task", "create", "-", text=json.dumps(dict(goal=name, brief=json.dumps(dict(turns=turns)), tier="orchestrator", scope=["."], output=name, verification="by eye", hand="far"))).split()[0]


def slow(name, seconds):
    return task(name, f"echo begun >>{name}; sleep {seconds}; echo ended >>{name}; uname -n")


def show(id):
    return json.loads(z("task", "show", id))


def field(t, *names):
    return next((t[n] for n in names if n in t), "")


def state(id):
    return field(show(id), "state", "State")


def lines(name):
    return there(f"cat {F}/work/{name} 2>/dev/null || true").split()


def begun(name):
    until(name + " to begin there", lambda: "begun" in lines(name), 30)


F = there("mktemp -d ~/zmora-far.XXXXXX")
assert re.fullmatch(r"/[\w./-]+/zmora-far\.\w{6}", F), F
try:
    subprocess.run([*SSH, f"cat > {F}/zmora"], stdin=open(BIN, "rb"), check=True)
    print("there:", there(f"chmod 700 {F}/zmora; mkdir {F}/work; uname -nsrm; {F}/zmora version"))
    print("here: ", " ".join(os.uname()[i] for i in (1, 0, 2, 4)))
    made["hand"] = subprocess.Popen([BIN, "hand", "--dir", os.path.join(D, "hand"), "--work", os.path.join(D, "work"), "--addr", f"127.0.0.1:{LOCAL}"], stdout=subprocess.DEVNULL)
    time.sleep(1)
    os.makedirs(DATA)
    with open(os.path.join(DATA, "config.json"), "w") as h:
        json.dump(dict(people=[dict(name="me", owner=True, token_hash="0" * 64)]), h)
    os.chmod(os.path.join(DATA, "config.json"), 0o600)
    daemon()
    line = hand()
    assert ADDR in line and "code=" in line, "no line to join with"
    forward()
    line = line.replace(f"{ADDR}:{FAR}", f"127.0.0.1:{FORWARD}")

    wrong = re.sub(r"fp=(.)", lambda m: "fp=" + ("0" if m[1] != "0" else "1"), line)
    said = z("hands", "join", ok=False, text=wrong + "\n")
    check("another certificate is refused", "certificate" in said and not said.startswith("joined"), said)
    said = z("hands", "join", ok=False, text=line + "\n")  # the code still works, so it was not sent before
    check("joins with the right one, by the same code", said.startswith("joined"), said)
    said = z("hands", "join", ok=False, text=line + "\n")
    check("the same machine does not join twice", "joined already" in said, said)

    t = task("where", "uname -n >where; cat where")
    until("a first task", lambda: state(t) == "done")
    host = there("uname -n")
    check("a command runs there and its file is there only", lines("where") == [host] and not os.path.exists(os.path.join(D, "work", "where")), lines("where"))
    check("its output came back", host in z("events", "--task", t))

    t = slow("a", 12)
    begun("a")
    os.kill(made["daemon"].pid, signal.SIGKILL)
    made["daemon"].wait()
    time.sleep(2)
    daemon()
    until("a to end", lambda: state(t) == "done")
    check("daemon killed in the middle: ran once", lines("a") == ["begun", "ended"], lines("a"))

    t = slow("b", 12)
    begun("b")
    cut("ssh")
    time.sleep(20)  # it ends while nobody can hear it
    was = state(t)
    forward()
    until("b to end", lambda: state(t) == "done")
    check("connection lost in the middle: ran once, and its result is fetched later", was == "running" and lines("b") == ["begun", "ended"], (was, lines("b")))

    t = slow("c", 20)
    begun("c")
    there(f"kill -9 $(cat {F}/pid)")
    time.sleep(2)
    hand()
    until("c to stop", lambda: state(t) not in ("queued", "running"), 120)
    time.sleep(20)
    x = show(t)
    check("hand killed in the middle: not run again, and a person is asked", state(t) == "blocked" and lines("c") == ["begun"], (state(t), lines("c")))
    print("     it says:", str(field(x, "detail", "Detail"))[:200])

    t = slow("d", 30)
    begun("d")
    began = time.time()
    z("stop", ok=False)
    until("d to stop there", lambda: not there(f"pgrep -f 'sleep 3[0]' || true"), 20)
    check(f"emergency stop reaches it ({time.time() - began:.1f} s)", lines("d") == ["begun"], lines("d"))
    z("resume")

    t = slow("e", 45)
    begun("e")
    cut("ssh")
    said = z("stop", ok=False)
    check("emergency stop says which machine it could not reach", "far" in said + z("hands"), said)
    time.sleep(3)
    still = there("pgrep -f 'sleep 4[5]' || true")
    forward()
    began = time.time()
    until("e to stop there", lambda: not there("pgrep -f 'sleep 4[5]' || true"), 30)
    check(f"and stops it once it answers again ({time.time() - began:.1f} s)", bool(still) and lines("e") == ["begun"], (still, lines("e")))
finally:
    for p in made.values():
        p.kill()
    there(f"kill -9 $(cat {F}/pid) 2>/dev/null; sleep 1; rm -rf {F}; ls -d {F} 2>/dev/null || true")
    shutil.rmtree(D, ignore_errors=True)
print("ALL PASS" if not bad else f"{len(bad)} FAILED")
sys.exit(bool(bad))
