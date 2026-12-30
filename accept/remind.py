# People ask for reminders in their own words, on the real models of this install; what was
# set is compared with what they meant. Usage: remind.py PROGRAM [--free-only]
# Uses a data folder of its own. Needs no browser.
import datetime as dt, hashlib, http.cookiejar, json, os, pathlib, re, socket, subprocess, sys, tempfile, time, urllib.parse, urllib.request
from zoneinfo import ZoneInfo

H, ROOT = os.path.abspath(sys.argv[1]), pathlib.Path(__file__).resolve().parent.parent
Z = ZoneInfo("Asia/Tokyo")  # not this machine's: whose clock counts is part of the test


def port():
    with socket.socket() as s:
        s.bind(("127.0.0.1", 0))
        return s.getsockname()[1]


def day(n):
    return (dt.datetime.now(Z) + dt.timedelta(days=n)).strftime("%Y-%m-%d")


def next_day(weekday):
    n = (weekday - dt.datetime.now(Z).weekday()) % 7 or 7
    return day(n)


ASK = [
    ("Remind me tomorrow at nine to call the dentist", "dentist", lambda: day(1) + " 09:00"),
    ("can you remind me every thursday evening at half past seven to put the bins out", "bins", lambda: "30 19 * * 4"),
    ("Remind me in two days at 15:20 that the parcel comes", "parcel", lambda: day(2) + " 15:20"),
    ("Every weekday at 8:45 am remind me to stretch", "stretch", lambda: "45 8 * * 1-5"),
    ("remind me on the first of every month at 10 to pay the rent", "rent", lambda: "0 10 1 * *"),
    ("Remind me next Friday at 6 pm to water the plants", "plants", lambda: next_day(4) + " 18:00"),
    ("I keep forgetting my pills. Nudge me daily at 21:30", "pill", lambda: "30 21 * * *"),
    ("What is seven times eight?", "", lambda: ""),
]
wp, hp, right = port(), port(), 0
with tempfile.TemporaryDirectory(prefix="zr") as d:
    data, work = d + "/data", d + "/work"
    os.makedirs(data), os.makedirs(work)
    subprocess.run([sys.executable, "-I", str(ROOT / "accept/config.py"), data + "/config.json", *sys.argv[2:]], check=True)
    c = json.load(open(data + "/config.json"))
    me = c["people"][0]
    me["token_hash"], me["tell"] = hashlib.sha256(b"remind-test").hexdigest(), {"zone": str(Z)}
    if "--free-only" in sys.argv:  # chats run on the orchestrator tier, which has nothing free
        ch = c["chains"][me["name"]]
        ch["orchestrator"] = dict(ch["orchestrator"], steps=ch["helpers"]["steps"])
    c["set_up"] = {me["name"]: True}
    json.dump(c, open(data + "/config.json", "w"))
    log = open(d + "/log", "w")
    z = subprocess.Popen([H, "up", "--data", data, "--work", work, "--browser", "none", "--hand", f"127.0.0.1:{hp}", "--web", f"127.0.0.1:{wp}"], stdout=log, stderr=log)
    base = f"http://127.0.0.1:{wp}"
    web = urllib.request.build_opener(urllib.request.HTTPCookieProcessor(http.cookiejar.CookieJar()))

    def post(path, **kv):
        q = urllib.request.Request(base + path, urllib.parse.urlencode(kv).encode(), {"Origin": base})
        return web.open(q, timeout=60)

    def cli(*a):
        return subprocess.run([H, *a, "--data", data], capture_output=True, text=True).stdout

    def schedules():
        return json.loads(cli("schedule", "list") or "[]")

    try:
        for _ in range(150):
            try:
                socket.create_connection(("127.0.0.1", wp), 1).close()
                break
            except OSError:
                time.sleep(0.1)
        post("/login", token="remind-test")
        for text, about, want in ASK:
            had, t = {s["id"] for s in schedules()}, time.time()
            r = post("/say", text=text)
            page = r.read().decode()
            chat = re.search(r"/c/(t_[0-9a-f]+)", r.geturl() + page).group(1)
            while time.time() - t < 240:
                task = json.loads(cli("task", "show", chat) or "{}")
                if task.get("State") in ("done", "failed", "cancelled", "blocked", "waiting_approval", "needs_input"):
                    break
                time.sleep(0.5)
            new = [s for s in schedules() if s["id"] not in had]
            got = "; ".join(s.get("cron") or dt.datetime.fromisoformat(s["once"].replace("Z", "+00:00")).astimezone(Z).strftime("%Y-%m-%d %H:%M") for s in new)
            good = task.get("State") == "done" and got == want() and all(about in s["text"].lower() for s in new)
            right += good
            steps = task.get("Steps") or [{}]
            said = (((steps[-1].get("Response") or {}).get("action") or {}).get("summary") or task.get("Detail") or "")[:130]
            print("ok  " if good else "FAIL", f"{time.time() - t:5.1f} s  {text[:50]!r}: {got or 'none'}", "" if good else f"(wanted {want() or 'none'})", [s["text"] for s in new], "|", task.get("State"), said.replace("\n", " "), flush=True)
    finally:
        z.terminate()
        z.wait(20)
print(f"{right} of {len(ASK)} right")
sys.exit(right != len(ASK))
