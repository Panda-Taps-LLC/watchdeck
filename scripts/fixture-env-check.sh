#!/bin/bash
# Is this shell's environment a fixture home's? Run it after sourcing a
# fixture's env file (scripts/fixture-home.sh --env FILE) and before
# starting or stopping the binary there.
#
#   scripts/fixture-env-check.sh FIXTUREDIR
#
# Exit 0 when every location the binary reads from its environment (HOME,
# XDG_CONFIG_HOME, XDG_CACHE_HOME, XDG_STATE_HOME, CLAUDE_CONFIG_DIR,
# CODEX_HOME, COPILOT_HOME and WATCHDECK_ACTIVITY) is set, absolute and, with symlinks resolved, inside
# FIXTUREDIR. Otherwise it names the first that is not and exits 2, so a
# fixture build that failed (an env file that is empty, missing or partial
# leaves your own values in place) never starts a dashboard against your
# real home, config or state dirs. walk.sh and demo-gif.sh run it; by hand,
# from the checkout (the env file ends with a cd into the fixture):
#
#   r=$PWD; scripts/fixture-home.sh /var/tmp/fx --env /var/tmp/fx.env &&
#     . /var/tmp/fx.env && "$r/scripts/fixture-env-check.sh" /var/tmp/fx &&
#     watchdeck ui --no-open
set -euo pipefail

if [ $# -ne 1 ] || [ -z "$1" ]; then
  echo "usage: $0 FIXTUREDIR" >&2
  exit 2
fi
exec python3 -I - "$1" <<'PY'
import os, sys

def refuse(msg):
    sys.stderr.write("fixture-env-check: %s; refusing to start the binary outside the fixture (did the fixture build fail?)\n" % msg)
    sys.exit(2)

fixture = sys.argv[1]
if not os.path.isdir(fixture):
    refuse("the fixture dir %s does not exist" % fixture)
root = os.path.realpath(fixture)
for k in ("HOME", "XDG_CONFIG_HOME", "XDG_CACHE_HOME", "XDG_STATE_HOME", "CLAUDE_CONFIG_DIR", "CODEX_HOME", "COPILOT_HOME", "WATCHDECK_ACTIVITY"):
    v = os.environ.get(k, "")
    if not v:
        refuse("%s is not set" % k)
    if not os.path.isabs(v):
        refuse("%s=%s is not an absolute path" % (k, v))
    r = os.path.realpath(v)
    if r != root and not r.startswith(root + os.sep):
        refuse("%s=%s is not inside the fixture %s" % (k, v, root))
PY
