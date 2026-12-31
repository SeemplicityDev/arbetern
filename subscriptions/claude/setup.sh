# The pod of a Claude subscription. It signs Claude Code in with the token of the pod's Secret, answers beforehand
# everything a first start would ask a person, and stays up for the calls that ask.sh makes.
set -eu
umask 077

say() { printf '{"time":"%s","level":"%s","msg":"%s","component":"subscription"}\n' "$(date -u +%Y-%m-%dT%H:%M:%SZ)" "$1" "$2"; }

export CLAUDE_CONFIG_DIR="$HOME/.claude"
mkdir -p "$CLAUDE_CONFIG_DIR"
printf '%s\n' '{"hasCompletedOnboarding":true,"autoUpdates":false,"projects":{"/workspace":{"hasTrustDialogAccepted":true,"hasCompletedProjectOnboarding":true}}}' > "$CLAUDE_CONFIG_DIR/.claude.json"

CLAUDE_CODE_OAUTH_TOKEN="$(cat /run/arbetern/token)"
export CLAUDE_CODE_OAUTH_TOKEN CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1 DISABLE_AUTOUPDATER=1
if ! claude auth status > /dev/null 2>&1 < /dev/null; then
    say ERROR "Claude Code did not take the token as a sign-in"
    exit 1
fi
unset CLAUDE_CODE_OAUTH_TOKEN

# A pod that is told to stop takes no new calls, and lets the ones it is answering finish.
stop() {
    while ls -d "${TMPDIR:-/tmp}"/call.* > /dev/null 2>&1; do sleep 1; done
    exit 0
}
trap stop TERM INT

touch "$HOME/ready"
say INFO "ready for calls"
while :; do
    sleep 60 &
    wait $! || true
    # What a call left behind that was killed before it could clear up.
    for call in "${TMPDIR:-/tmp}"/call.*; do
        if [ -f "$call/pid" ] && ! kill -0 "$(cat "$call/pid")" 2> /dev/null; then rm -rf "$call"; fi
    done
done
