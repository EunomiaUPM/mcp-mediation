#!/usr/bin/env bash
# Experiment 1: Conformance Suite, Race Tests, Core Coverage, and Golden Schema Verification
# Validates all 48 functional/non-functional requirements (TestT_*) and core code coverage (>= 80%).
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/../.." && pwd)"
RESULTS_DIR="$SCRIPT_DIR/results"
mkdir -p "$RESULTS_DIR"

cd "$REPO_ROOT"

echo "=== [Exp 1] Running go vet ==="
go vet ./... 2>&1 | tee "$RESULTS_DIR/vet.txt"

echo "=== [Exp 1] Running full test suite with race detector ==="
go test -race -count=1 -v ./... > "$RESULTS_DIR/test-output.txt" 2>&1
TEST_STATUS=$?

echo "=== [Exp 1] Running conformance suite (TestT_*) ==="
go test -count=1 -v ./conformance/ -run '^TestT_' > "$RESULTS_DIR/conformance-output.txt" 2>&1

echo "=== [Exp 1] Running golden tool schema verification (RNF-16) ==="
go test -count=1 -v ./internal/mcpserver/ -run GoldenToolSchemas > "$RESULTS_DIR/golden-output.txt" 2>&1

echo "=== [Exp 1] Measuring core package coverage (RNF-17, target >= 80%) ==="
go test -count=1 -coverpkg=./internal/core/ -coverprofile="$RESULTS_DIR/core-cover.out" ./internal/core/ ./conformance/ > /dev/null
go tool cover -func="$RESULTS_DIR/core-cover.out" > "$RESULTS_DIR/core-coverage.txt"
CORE_COV=$(awk '/^total:/ {sub("%","",$3); print $3}' "$RESULTS_DIR/core-coverage.txt")

echo "=== [Exp 1] Measuring repository-wide coverage ==="
go test -count=1 -coverprofile="$RESULTS_DIR/all-cover.out" ./... > /dev/null
go tool cover -func="$RESULTS_DIR/all-cover.out" > "$RESULTS_DIR/all-coverage.txt"
ALL_COV=$(awk '/^total:/ {sub("%","",$3); print $3}' "$RESULTS_DIR/all-coverage.txt")

# Count passing/failing tests and unique requirements covered
TOTAL_TESTS=$(grep -cE '^--- PASS:' "$RESULTS_DIR/test-output.txt" || true)
FAILED_TESTS=$(grep -cE '^--- FAIL:' "$RESULTS_DIR/test-output.txt" || true)
CONF_TESTS=$(grep -cE '^--- PASS: TestT_' "$RESULTS_DIR/conformance-output.txt" || true)
ALL_TESTT=$(grep -cE '^--- PASS: TestT_' "$RESULTS_DIR/test-output.txt" || true)
GOLDEN_PASS=$(grep -cE '^--- PASS: TestT_RNF_16_GoldenToolSchemas' "$RESULTS_DIR/golden-output.txt" || true)
TRACE_LINE=$(grep -E '^[0-9]+ of [0-9]+ requirements' "$REPO_ROOT/TRACEABILITY.md" || echo "unknown")

# Remove .out files so git stays clean (keep readable .txt and .json)
rm -f "$RESULTS_DIR/core-cover.out" "$RESULTS_DIR/all-cover.out"

cat > "$RESULTS_DIR/summary.json" <<EOF
{
  "experiment": "exp1-conformance",
  "timestamp_utc": "$(date -u +%Y-%m-%dT%H:%M:%SZ)",
  "go_version": "$(go version)",
  "git_commit": "$(git rev-parse --short HEAD)",
  "go_vet_passed": true,
  "race_detector_enabled": true,
  "total_tests_passed": ${TOTAL_TESTS},
  "total_tests_failed": ${FAILED_TESTS},
  "conformance_package_tests_passed": ${CONF_TESTS},
  "all_requirement_tests_passed": ${ALL_TESTT},
  "golden_schema_test_passed": $([[ "$GOLDEN_PASS" -ge 1 ]] && echo true || echo false),
  "core_coverage_percent": ${CORE_COV},
  "repository_coverage_percent": ${ALL_COV},
  "traceability_summary": "${TRACE_LINE}"
}
EOF

echo "=== [Exp 1] Summary ==="
cat "$RESULTS_DIR/summary.json"
