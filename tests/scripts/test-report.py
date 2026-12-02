#!/usr/bin/env python3
"""Turn Go and Playwright test events into durable, per-test run reports."""

import json
import re
import sys
from collections import Counter
from functools import lru_cache
from pathlib import Path
from urllib.parse import quote


ROOT = Path.cwd()
RUN = Path(sys.argv[2])
MODULE = next(line.split()[1] for line in (ROOT / "go.mod").read_text().splitlines()
              if line.startswith("module "))
FRAME = re.compile(r"(?P<file>[^\s():]+\.(?:go|js|py|sh)):(?P<line>\d+)")
GO_TEST = re.compile(r"^func ((?:Test|Example)\w*)\s*\(", re.M)
GO_CONTROL = re.compile(r"^\s*(?:=== (?:RUN|PAUSE|CONT|NAME)|--- (?:PASS|FAIL|SKIP)):?")


def write_record(stream, *fields):
    stream.write("\t".join(str(field).replace("\t", " ").replace("\n", " ")
                             for field in fields) + "\n")


@lru_cache(maxsize=None)
def package_sources(package):
    if package == MODULE:
        directory = ROOT
    elif package.startswith(MODULE + "/"):
        directory = ROOT / package[len(MODULE) + 1:]
    else:
        return {}
    sources = {}
    for file in sorted(directory.glob("*_test.go")):
        relative = file.relative_to(ROOT).as_posix()
        for test_name in GO_TEST.findall(file.read_text(errors="replace")):
            sources[test_name] = relative
    return sources


def go_events():
    source = RUN / "unit" / "out.log"
    output = RUN / "unit" / "go.events"
    active = {}
    package_tests = Counter()
    package_failures = set()
    package_output = {}
    begun = 0
    crashes = 0

    with source.open(errors="replace") as raw, output.open("w") as events:
        for line in raw:
            try:
                event = json.loads(line)
            except json.JSONDecodeError:
                continue
            if not isinstance(event, dict):
                continue
            action = event.get("Action")
            package = event.get("Package", "")
            name = event.get("Test", "")
            identity = package.removeprefix(MODULE + "/") + "/" + name if name else ""

            if name and action == "run":
                source_file = package_sources(package).get(name.split("/", 1)[0], "")
                active[identity] = source_file
                package_tests[package] += 1
                begun += 1
                write_record(events, "BEGIN", identity, source_file)
            elif name and action in ("pass", "fail", "skip"):
                active.pop(identity, None)
                if action == "fail":
                    package_failures.add(package)
                write_record(events, "TEST", action.upper(), identity,
                             round(float(event.get("Elapsed", 0)) * 1000))
            elif name and action == "output":
                for message in event.get("Output", "").splitlines():
                    if GO_CONTROL.match(message):
                        continue
                    helper = re.match(r"^\s*(?:([^ ]+_test\.go):(\d+):\s*)?(ASSERT|NOTE)\s+(.*)$", message)
                    if helper:
                        location = f"{helper.group(1)}:{helper.group(2)}: " if helper.group(1) else ""
                        value = location + helper.group(4)
                        if helper.group(3) == "ASSERT":
                            write_record(events, "ASSERT", identity, value)
                        else:
                            write_record(events, "NOTE", identity, value)
                    else:
                        frame = FRAME.search(message)
                        if frame:
                            write_record(events, "FRAME", identity, message.strip())
                        elif message.strip():
                            write_record(events, "NOTE", identity, message.strip())
            elif action in ("fail", "build-fail") and package:
                if package not in package_failures and not package_tests[package]:
                    crash_id = package.removeprefix(MODULE + "/") + "/[package]"
                    write_record(events, "TEST", "CRASH", crash_id, 0)
                    for message in package_output.get(package, []):
                        frame = FRAME.search(message)
                        if frame:
                            write_record(events, "FRAME", crash_id, message.strip())
                        elif message.strip():
                            write_record(events, "NOTE", crash_id, message.strip())
                    package_failures.add(package)
                    crashes += 1
            elif action == "output" and package:
                package_output.setdefault(package, []).extend(event.get("Output", "").splitlines())

        # The Go stream reports a terminal action for every test it started.
        # This expected count lets the shell reporter detect a missing record.
        write_record(events, "SUMMARY", begun + crashes)


def scenario_events():
    """Record a tier-level check when its engine has no per-test event API."""
    tier, source_name, return_code, elapsed = sys.argv[3:7]
    folder = RUN / tier
    events_path = folder / "scenario.events"
    identity = tier + "/suite"
    raw_path = folder / "out.log"
    with events_path.open("w") as events:
        write_record(events, "BEGIN", identity, source_name)
        if raw_path.exists():
            for line in raw_path.read_text(errors="replace").splitlines():
                assertion = re.search(r"ASSERT\s+(.+)$", line)
                if assertion:
                    write_record(events, "ASSERT", identity, assertion.group(1))
                elif line.strip():
                    traceback = re.search(r'File "(.+)", line (\d+)', line)
                    if traceback and Path(traceback.group(1)).name == Path(source_name).name:
                        write_record(events, "FRAME", identity,
                                     f"{source_name}:{traceback.group(2)}: {line.strip()}")
                    else:
                        write_record(events, "NOTE", identity, line.strip())
        if int(return_code) >= 124:
            write_record(events, "NOTE", identity, f"tier timeout after {elapsed}s")
        else:
            status = "PASS" if return_code == "0" else "FAIL"
            write_record(events, "TEST", status, identity, round(float(elapsed) * 1000))
            write_record(events, "SUMMARY", 1)


def test_log_name(identity):
    encoded = quote(identity, safe="")
    if len(encoded) > 180:
        import hashlib
        encoded = encoded[:140] + "-" + hashlib.sha256(identity.encode()).hexdigest()[:16]
    return encoded + ".log"


def read_events(path, tests, issues):
    local = {}
    terminal = 0
    expected = None
    for line_number, line in enumerate(path.read_text(errors="replace").splitlines(), 1):
        fields = line.split("\t")
        kind = fields[0]
        if kind == "SUMMARY":
            if expected is not None or len(fields) != 2:
                issues.append(f"{path.name}:{line_number}: invalid SUMMARY record")
                continue
            try:
                expected = int(fields[1])
            except ValueError:
                issues.append(f"{path.name}:{line_number}: invalid SUMMARY count")
            continue
        if kind == "TEST":
            if len(fields) != 4:
                issues.append(f"{path.name}:{line_number}: malformed TEST record")
                continue
            _, status, identity, millis = fields
            if status not in ("PASS", "FAIL", "SKIP", "ERROR", "CRASH"):
                issues.append(f"{path.name}:{line_number}: unknown test status {status}")
                continue
            terminal += 1
            value = millis
        elif kind == "BEGIN":
            if len(fields) != 3:
                issues.append(f"{path.name}:{line_number}: malformed BEGIN record")
                continue
            _, identity, value = fields
        elif kind in ("NOTE", "ASSERT", "FRAME"):
            if len(fields) != 3:
                issues.append(f"{path.name}:{line_number}: malformed {kind} record")
                continue
            _, identity, value = fields
        else:
            issues.append(f"{path.name}:{line_number}: unknown record {kind}")
            continue

        test = local.setdefault(identity, {
            "source": "", "began": False, "status": "", "ms": 0, "lines": []
        })
        if kind == "BEGIN":
            if test["began"] or test["status"]:
                issues.append(f"{path.name}:{line_number}: duplicate or late BEGIN for {identity}")
            test["began"] = True
            test["source"] = value
        elif kind == "TEST":
            if test["status"] or (not test["began"] and status not in ("CRASH", "SKIP")):
                issues.append(f"{path.name}:{line_number}: duplicate TEST or missing BEGIN for {identity}")
            test["status"] = status
            try:
                test["ms"] = int(value)
            except ValueError:
                issues.append(f"{path.name}:{line_number}: invalid test duration")
        else:
            test["lines"].append((kind, value))

    if expected is None or terminal != expected:
        issues.append(f"{path.name}: SUMMARY={expected}, counted={terminal}")
    for identity, test in local.items():
        if identity in tests:
            issues.append(f"{path.name}: duplicate identity {identity}")
        tests[identity] = test


def frame_matches(frame, source):
    match = FRAME.search(frame)
    return bool(match and source and (
        match.group("file") == Path(source).name or
        match.group("file") == source or
        match.group("file").endswith("/" + source)
    ))


def failure_lines(identity, test):
    status = test["status"]
    if status in ("PASS", "SKIP"):
        return []
    assertions = [message for kind, message in test["lines"] if kind == "ASSERT"]
    if status == "FAIL" and assertions:
        return [f"FAIL {identity} {message}" for message in assertions]
    frames = [message for kind, message in test["lines"]
              if kind == "FRAME" and frame_matches(message, test["source"])]
    if status == "ERROR":
        last_frame = FRAME.search(frames[-1]).group() if frames else "unavailable"
        return [f"ERROR {identity} {test['source'] or '[source unavailable]'}: "
                f"no TEST after BEGIN; last engine frame: {last_frame}"]
    if status == "FAIL" and frames:
        return [f"FAIL {identity} {frames[-1]}"]
    if status == "CRASH":
        crash_frame = next((message for kind, message in test["lines"]
                            if kind == "FRAME" and
                            (not test["source"] or frame_matches(message, test["source"]))), "")
        if crash_frame:
            return [f"TEST CRASH {identity} {crash_frame}"]
    context = next((message for _, message in test["lines"] if message.strip()), "")
    return [f"{status} {identity} {test['source'] or '[source unavailable]'} {context}".rstrip()]


def render():
    tiers = sys.argv[3:]
    run_id = RUN.name
    tier_rows = []
    tests = []
    failures = []
    issues = []
    counts = Counter()
    details = RUN / "detail"
    details.mkdir(exist_ok=True)

    with (RUN / "raw.log").open("w") as raw:
        for tier in tiers:
            folder = RUN / tier
            result = folder / "result"
            rc, elapsed = result.read_text().split()
            engine_log = folder / "out.log"
            raw.write(f"===== {tier} =====\n")
            if engine_log.exists():
                raw.write(engine_log.read_text(errors="replace"))
                if engine_log.stat().st_size:
                    raw.write("\n")

            parsed = {}
            tier_issues = []
            for events_file in sorted(folder.glob("*.events")):
                read_events(events_file, parsed, tier_issues)
            if rc != "0" and not any(
                    t["status"] in ("FAIL", "ERROR", "CRASH") or
                    (t["began"] and not t["status"])
                    for t in parsed.values()):
                parsed["[engine]/suite"] = {
                    "source": "", "began": True, "status": "CRASH",
                    "ms": round(float(elapsed) * 1000),
                    "lines": [("NOTE", f"runner exit {rc}; see {tier}/out.log")]
                }
            if not parsed:
                tier_issues.append(f"{tier}: no test records")

            tier_dir = details / tier
            tier_dir.mkdir(exist_ok=True)
            tier_failed = rc != "0" or bool(tier_issues)
            for identity, test in sorted(parsed.items()):
                if test["began"] and not test["status"]:
                    test["status"] = "ERROR"
                if not test["status"]:
                    test["status"] = "CRASH"
                filename = test_log_name(identity)
                detail_path = tier_dir / filename
                with detail_path.open("w") as detail:
                    write_record(detail, "BEGIN", identity, test["source"])
                    for kind, value in test["lines"]:
                        if (kind == "FRAME" and test["source"] and
                                not frame_matches(value, test["source"])):
                            continue
                        write_record(detail, kind, value)
                    write_record(detail, "TEST", test["status"], identity, test["ms"])
                write_record_list = [tier, test["status"], identity, test["ms"],
                                     f"detail/{tier}/{filename}"]
                tests.append(write_record_list)
                counts[test["status"]] += 1
                failures.extend(failure_lines(identity, test))
                if test["status"] in ("FAIL", "ERROR", "CRASH"):
                    tier_failed = True
            issues.extend(tier_issues)
            tier_rows.append((tier, "FAIL" if tier_failed else "PASS", elapsed))

    with (RUN / "tests.txt").open("w") as listing:
        listing.write("tier\tstatus\ttest\tmilliseconds\tdetail\n")
        for row in tests:
            listing.write("\t".join(map(str, row)) + "\n")

    failures.extend(f"COUNT MISMATCH {issue}" for issue in issues)
    (RUN / "failures.txt").write_text("".join(line + "\n" for line in failures))
    (RUN / "full.log").symlink_to("raw.log")

    elapsed = (RUN / "elapsed").read_text().strip()
    overall_failed = any(status == "FAIL" for _, status, _ in tier_rows) or bool(issues)
    overall_failed = overall_failed or any(counts[s] for s in ("FAIL", "ERROR", "CRASH"))
    overall = "FAIL" if overall_failed else "PASS"
    lines = [f"[tiller-router tests] {run_id}"]
    lines.extend(f"  {tier:<8} {status} {duration}s" for tier, status, duration in tier_rows)
    lines.append(f"  overall  {overall} {elapsed}s")
    if issues:
        lines.append("  COUNT MISMATCH: counts unreliable")
    else:
        lines.append("  " + " ".join(f"{status.lower()}={counts[status]}"
                                    for status in ("PASS", "FAIL", "ERROR", "SKIP", "CRASH")))
    lines.extend("  " + failure[:240] for failure in failures[:3])
    lines.append(f"  detail: {RUN}/")
    summary = "\n".join(lines) + "\n"
    (RUN / "summary.txt").write_text(summary)

    timing_lines = ["Tier wall time", *[f"{t:<8} {status:<4} {duration}s"
                    for t, status, duration in tier_rows], "", "Per-test wall time"]
    for tier in tiers:
        log = RUN / tier / "out.log"
        if log.exists():
            timing_lines.extend(line.strip() for line in log.read_text(errors="replace").splitlines()
                                if "phase: " in line)
    timing_lines.extend(f"{int(row[3]) / 1000:9.3f}s  {row[0]:<8} {row[1]:<6} {row[2]}"
                        for row in sorted(tests, key=lambda item: int(item[3]), reverse=True))
    (RUN / "timings.txt").write_text("\n".join(timing_lines) + "\n")
    print(summary, end="")
    return 1 if overall_failed else 0


def full_test(identity):
    matches = []
    for line in (RUN / "tests.txt").read_text().splitlines()[1:]:
        tier, _, name, _, path = line.split("\t", 4)
        if identity == name or identity == name.rsplit("/", 1)[-1]:
            matches.append(RUN / path)
    if len(matches) != 1:
        print(f"expected one match for {identity!r}, found {len(matches)}", file=sys.stderr)
        return 1
    sys.stdout.write(matches[0].read_text())
    return 0


if sys.argv[1] == "go":
    go_events()
elif sys.argv[1] == "scenario":
    scenario_events()
elif sys.argv[1] == "render":
    sys.exit(render())
elif sys.argv[1] == "full":
    sys.exit(full_test(sys.argv[3]))
