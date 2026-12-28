"""Run tinycode on random tasks of SWE-bench Verified and grade it with the official tests.

    uv run --with swebench --with datasets bench/swebench.py --tasks 10 --budget 1

Needs Docker and OPENROUTER_API_KEY. Each task is a real bug from a Python project. tinycode
works in the task's own container and sees only the bug report. The tests that decide are
added later, by the official grader.
"""
import argparse, json, os, pathlib, random, re, shutil, subprocess, sys, time

from datasets import load_dataset

PROMPT = """Fix the issue below in the project in this folder.
Change the source code only, not the existing tests. First reproduce the problem, then fix the cause, then check your fix and run the tests of the part you changed. Delete any helper files you made. Nobody can answer questions, so decide yourself.

<issue>
{issue}
</issue>"""


def run(*args, **options):
    return subprocess.run(args, text=True, capture_output=True, errors="replace", **options)


def solve(task, binary, model, limit, log):
    """Let tinycode work on one task. Returns its changes as a patch, and what it cost."""
    box = "tinycode-" + task["instance_id"]
    run("docker", "rm", "-f", box)
    started = run("docker", "run", "-d", "--platform", "linux/amd64", "--name", box, task["image"], "sleep", "infinity")
    if started.returncode:
        raise RuntimeError(started.stderr[-500:])
    try:
        settings = {"model": model, "maxSteps": 150, "maxCost": limit}
        setup = "mkdir -p /root/.tinycode && cat > /root/.tinycode/settings.json"
        run("docker", "exec", "-i", box, "sh", "-c", setup, input=json.dumps(settings), check=True)
        run("docker", "cp", str(binary), box + ":/usr/local/bin/tinycode", check=True)
        run("docker", "cp", os.path.realpath("/etc/ssl/cert.pem"), box + ":/root/cert.pem", check=True)

        command = 'source /opt/miniconda3/bin/activate testbed; cd /testbed; exec timeout 1500 tinycode -yolo "$0"'
        # "-e NAME" without a value passes the key on without showing it in the process list.
        done = run("docker", "exec", "-e", "OPENROUTER_API_KEY", "-e", "SSL_CERT_FILE=/root/cert.pem", box,
                   "bash", "-c", command, PROMPT.format(issue=task["problem_statement"]))
        log.write_text(done.stdout + done.stderr)
        run("docker", "exec", box, "git", "-C", "/testbed", "add", "-A", check=True)
        patch = run("docker", "exec", box, "git", "-C", "/testbed", "diff", "--cached", "HEAD", check=True).stdout
    finally:
        run("docker", "rm", "-f", box)
    costs = re.findall(r"\$([0-9.]+) so far\]", done.stdout)
    # Without a cost line, count the whole limit, so that the budget is always safe.
    return patch, float(costs[-1]) if costs else limit, done.stdout.count("● ")


def grade(name, predictions, run_id, out):
    """The official grader puts in the hidden tests and runs them. Returns its report."""
    graded = run(sys.executable, "-m", "swebench.harness.run_evaluation", "-d", "SWE-bench/SWE-bench_Verified",
                 "-i", name, "-p", str(predictions), "-id", run_id, "--max_workers", "1", cwd=out)
    (out / f"{name}.{run_id}.txt").write_text(graded.stdout + graded.stderr)
    for report in out.glob(f"logs/run_evaluation/{run_id}/*/{name}/report.json"):
        return json.loads(report.read_text())[name]
    return None


def judge(name, patch, out):
    """Returns the result, and the tests that fail here even with the correct answer."""
    if not patch.strip():
        return "not solved", []
    predictions = out / (name + ".json")
    predictions.write_text(json.dumps([{"instance_id": name, "model_name_or_path": "tinycode", "model_patch": patch}]))
    report = grade(name, predictions, "tinycode", out)
    if report and report["resolved"]:
        return "solved", []
    # Some tests need a website that has changed since, so they always fail. To find
    # them, grade the correct answer ("gold") too, and do not count those tests.
    gold = grade(name, "gold", "gold", out)
    if not report or not gold:
        return "GRADER FAILED", []
    broken, wrong = failures(gold), failures(report)
    if broken and not wrong - broken:
        return "solved, but a test is broken", sorted(broken)
    return "not solved", sorted(broken)


def failures(report):
    status = report["tests_status"]
    return set(status["FAIL_TO_PASS"]["failure"] + status["PASS_TO_PASS"]["failure"])


def main():
    p = argparse.ArgumentParser()
    p.add_argument("--tasks", type=int, default=10)
    p.add_argument("--seed", type=int, default=1, help="another number picks other random tasks")
    p.add_argument("--only", nargs="*", help="run these task names")
    p.add_argument("--budget", type=float, default=1, help="dollars for the whole run")
    p.add_argument("--model", default="deepseek/deepseek-v4.1-flash-1214")
    p.add_argument("--out", type=pathlib.Path, default=pathlib.Path("bench/results"))
    p.add_argument("--keep-images", action="store_true")
    o = p.parse_args()

    out = o.out.resolve()
    out.mkdir(parents=True, exist_ok=True)
    binary = out / "tinycode-linux"
    subprocess.run(["go", "build", "-o", str(binary), "."], check=True, cwd=pathlib.Path(__file__).parent.parent,
                   env={**os.environ, "GOOS": "linux", "GOARCH": "amd64", "CGO_ENABLED": "0"})

    tasks = {t["instance_id"]: t for t in load_dataset("SWE-bench/SWE-bench_Verified", split="test")}
    random.seed(o.seed)
    names = o.only or random.sample(sorted(tasks), o.tasks)

    spent, results = 0.0, {}
    for name in names:
        if spent >= o.budget:
            print("the budget is used up")
            break
        if shutil.disk_usage(out).free < 8e9:
            print("less than 8 GB of disk space is left")
            break
        task, start = tasks[name], time.time()
        run("docker", "pull", "-q", "--platform", "linux/amd64", task["image"], check=True)
        try:
            patch, cost, calls = solve(task, binary, o.model, o.budget - spent, out / (name + ".log"))
            spent += cost
            (out / (name + ".patch")).write_text(patch)
            result, broken = judge(name, patch, out)
        finally:
            if not o.keep_images:
                run("docker", "rmi", "-f", task["image"])
        results[name] = {"result": result, "broken_tests": broken, "cost": cost, "tool_calls": calls, "seconds": round(time.time() - start)}
        (out / "results.json").write_text(json.dumps(results, indent=2))
        print(f"{name:32} {result:28} ${cost:.4f}  {calls} tool calls  {results[name]['seconds']}s", flush=True)
    official = sum(r["result"] == "solved" for r in results.values())
    real = sum(r["result"].startswith("solved") for r in results.values())
    print(f"\n{official} of {len(results)} solved by the official rules, {real} without broken tests, ${spent:.4f} in total")


main()
