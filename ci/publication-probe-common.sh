# Shared log/evidence gate for the two independent probe groups.
require_names() {
  python3 ci/check-test-events.py "$2" "$3"
}

run_required() {
  label=$1
  names=$2
  shift 2
  log="${PUBLICATION_LOG_DIR:-/evidence}/$label.log"
  if ! "$@" >"$log" 2>&1; then
    cat "$log"
    return 1
  fi
  cat "$log"
  require_names "$label" "$names" "$log"
}
