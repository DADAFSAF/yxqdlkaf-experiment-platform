"""Compare production edges and run identical failure fixtures on both revisions."""
import io
import json
import os
import re
import subprocess
import tempfile
import zipfile
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]
CHECKER = Path("tests/architecture")
EXPECTED_RECEIPT = (
    "sends=1 tasks=1 operation=op-record handle=native "
    "receipt_writes=2 release_attempts=2 finished=true"
)
# Required names prevent a renamed, skipped or unmatched test from passing.
CONTRACTS = {
    "bootstrap": {"TestArchitectureOriginalHandleDigest"},
    "catalog": {
        "TestLoadAndSearch", "TestInvalidDeclarations",
    },
    "dispatch": {
        "TestRecoverOnlyThroughRetainedBinding", "TestArchitectureControlIdentity",
        "TestOutageStopUsesOnlyOriginalCommittedOperation",
    },
    "executor": {
        "TestHarnessLostResponseDoesNotReplay", "TestReservationWithdrawBeforeCreation",
        "TestReservationRedeemOnceAndPrepareFailure", "TestReservationWithdrawalRace",
    },
    "runtime": {
        "TestArchitectureReceiptLoss",
        "TestRecoveryRequiresNativeRelease",
        "TestTrafficRecoveryClosesOnlyStepsWithConfirmedNonDelivery",
        "TestDispatcherToExecutorChecksDeadlineAndRevocation",
        "TestRecordedDispatchNeverRepeatsAStartToRetryReceiptStorage",
        "TestCancellationWithdrawsPermitBeforeCommitAndStopsAfterCommit",
        "TestOutageCancellationKeepsOriginalKeyAndDeadline",
        "TestInvalidCancellationPreservesStartPermit",
        "TestManualReviewReleasesOnlySelectedOperation",
    },
    "transport": {
        "TestArchitectureHistoryDoesNotReconcile",
        "TestReviewDownloadChecksCurrentFileAndKeepsPublishedResult",
        "TestEvidenceRejectsInvalidIdentity",
    },
}


def git(*args):
    return subprocess.check_output(["git", *args], cwd=ROOT)


def contract_facts(directory, label):
    required = {(pkg, name) for pkg, names in CONTRACTS.items() for name in names}
    pattern = "^(" + "|".join(sorted(name for _, name in required)) + ")$"
    result = subprocess.run(
        ["go", "test", "-json", "-count=1", "-run", pattern,
         *["./internal/" + pkg for pkg in CONTRACTS]],
        cwd=directory, stdout=subprocess.PIPE, text=True, encoding="utf-8", check=False,
    )
    passed, skipped, facts = set(), set(), []
    for line in result.stdout.splitlines():
        event = json.loads(line)
        case = (event.get("Package", "").split("/")[-1], event.get("Test", ""))
        if event["Action"] == "pass" and case in required:
            passed.add(case)
        if event["Action"] == "skip":
            skipped.add(case)
        output = event.get("Output", "")
        if "ARCH_FACT " in output and case == ("runtime", "TestArchitectureReceiptLoss"):
            facts.append(output.split("ARCH_FACT ", 1)[1].strip())
        if result.returncode and output:
            print(output, end="")
    print(f"EXP-05/06 {label} cases={len(passed)} facts={facts}", flush=True)
    if result.returncode or required - passed or skipped or facts != [EXPECTED_RECEIPT]:
        print(f"{label} contracts UNVERIFIED missing={sorted(required-passed)} skipped={sorted(skipped)}")
        return None
    return facts


def contract_source(test, target):
    """Keep candidate assertions but use the baseline fixture's Go request type."""
    source = test.read_bytes()
    if test.name != "harness_http_test.go" or target.name != "executor":
        return source
    fixture = target / "harness_http_fixture_test.go"
    if not fixture.exists():
        return source
    current = b'harness "github.com/DADAFSAF/yxqdlkaf-sdk/harness-sdk/go"'
    legacy = b'harness "github.com/DADAFSAF/yxqdlkaf-agent-harness/clients/go"'
    imports = [line.strip() for line in fixture.read_bytes().splitlines()]
    if legacy in imports and current not in imports:
        print("replay: use baseline Harness import for executor fixture")
        return re.sub(rb'(?m)^(\s*)' + re.escape(current) + rb'(?=\r?$)', rb'\g<1>' + legacy, source)
    return source


def replay_contracts(folder, candidate):
    if not (folder / "internal/runtime").is_dir():
        print("baseline has no V3 runtime; contract comparison UNVERIFIED")
        return 1
    # Overlay the exact shared contract sources on the baseline's own test helpers.
    # Copying unrelated candidate tests would also replace version-specific fixtures.
    for pkg, required in CONTRACTS.items():
        target = folder / "internal" / pkg
        if not target.is_dir():
            print(f"baseline contract package missing: {pkg}")
            return 1
        copied = set()
        for test in (ROOT / "internal" / pkg).glob("*_test.go"):
            names = set(re.findall(r"^func\s+(Test\w+)\s*\(", test.read_text(encoding="utf-8"), re.MULTILINE))
            selected = names & required
            if selected:
                (target / test.name).write_bytes(contract_source(test, target))
                copied.update(selected)
        if copied != required:
            print(f"missing candidate contract sources in {pkg}: {sorted(required - copied)}")
            return 1
    previous = contract_facts(folder, "baseline")
    if not previous or previous != candidate:
        print("EXP-06 fault comparison FAILED")
        return 1
    return 0


def replay_rules(folder, run):
    old = folder / CHECKER
    if not (old / "main.go").exists():
        print("baseline checker absent; prior rule replay UNVERIFIED (first introduction)")
        return 0
    def sources(path):
        return {file.name: file.read_bytes() for file in path.glob("*.go")}
    if sources(old) == sources(ROOT / CHECKER):
        print("rule sources identical")
        return 0
    print("old rules against candidate; prior rejection must be reviewed", flush=True)
    # Compile inside the baseline module for internal imports. Scan the candidate.
    binary = folder / ("baseline-check.exe" if os.name == "nt" else "baseline-check")
    old_result = run(["go", "build", "-o", str(binary), "./tests/architecture"], cwd=folder)
    if old_result.returncode == 0:
        old_result = run([str(binary)], cwd=ROOT)
    old_tests = run(["go", "test", "-count=1", "./tests/architecture"], cwd=folder)
    return int(bool(old_result.returncode or old_tests.returncode))


def architecture(run):
    base = os.environ.get("PG_ARCH_BASE")
    candidate = os.environ.get("PG_ARCH_HEAD")
    cmd = ["go", "run", "./tests/architecture"]
    try:
        facts = contract_facts(ROOT, "candidate")
        if not base and not candidate:
            return int(bool(run(cmd).returncode or not facts))
        if not base or not candidate:
            raise ValueError("set PG_ARCH_BASE and PG_ARCH_HEAD together")
        before = git("rev-parse", "--verify", "--end-of-options", base + "^{commit}").decode().strip()
        head = git("rev-parse", "HEAD").decode().strip()
        dirty = bool(git("status", "--porcelain"))
        print(f"architecture base={before} candidate={candidate} HEAD={head} dirty={dirty}", flush=True)
        if candidate != "WORKTREE" and (candidate != head or dirty or before == head):
            raise ValueError("candidate must match a clean independent checkout")
        with tempfile.TemporaryDirectory() as name:
            folder = Path(name)
            data = git("archive", "--format=zip", before)
            with zipfile.ZipFile(io.BytesIO(data)) as archive:
                archive.extractall(folder)
            if not (folder / "go.mod").is_file():
                raise ValueError("baseline does not contain a Go module")
            checks = [run([*cmd, folder]).returncode, not facts,
                      replay_rules(folder, run), replay_contracts(folder, facts)]
            return int(any(checks))
    except (ValueError, OSError, subprocess.CalledProcessError, zipfile.BadZipFile) as exc:
        print(f"architecture diff UNVERIFIED: {exc}", flush=True)
        run(cmd)
        return 1
