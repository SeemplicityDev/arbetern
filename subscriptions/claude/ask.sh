# One model call: ask.sh <model> <effort> <most output tokens>. The files of the call arrive on standard input as a tar
# archive, and Claude Code's own output is the answer.
set -u
umask 077

call="$(mktemp -d "${TMPDIR:-/tmp}/call.XXXXXX")" || exit 70
trap 'rm -rf "$call"' EXIT
echo $$ > "$call/pid"
exec 3<&0
timeout 60 tar -xf - -C "$call" <&3 || exit 65
cp -R "$HOME/.claude" "$call/.claude" || exit 70
cd /workspace || exit 70

CLAUDE_CODE_OAUTH_TOKEN="$(cat /run/arbetern/token)" || exit 77
export CLAUDE_CODE_OAUTH_TOKEN
# Whatever Claude Code writes lands in the folder of the call and goes with it.
export HOME="$call" TMPDIR="$call" CLAUDE_CONFIG_DIR="$call/.claude"
export CLAUDE_CODE_MAX_OUTPUT_TOKENS="$3"
export CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1 DISABLE_AUTOUPDATER=1
# The conversation goes to the model as the session holds it: continued where it stops, never summarised, every tool listed whole.
export CLAUDE_CODE_RESUME_INTERRUPTED_TURN=1 DISABLE_COMPACT=1 ENABLE_TOOL_SEARCH=false CLAUDE_CODE_MAX_MCP_DESCRIPTION_LENGTH=1000000 ENABLE_PROMPT_CACHING_1H=1
# A failed call is made elsewhere at once, which is faster than trying again, and never with another model.
export CLAUDE_CODE_MAX_RETRIES=0 CLAUDE_CODE_DISABLE_NONSTREAMING_FALLBACK=1 CLAUDE_CODE_NO_MODEL_FALLBACK=1
# "@/some/file" in a message would otherwise read that file into the conversation, the token's included. The Read rule below refuses it a second time.
export CLAUDE_CODE_DISABLE_ATTACHMENTS=1

set -- --model "$1" ${2:+--effort "$2"}
if [ -s "$call/tools.json" ]; then
    set -- "$@" --mcp-config "{\"mcpServers\":{\"session\":{\"command\":\"/bin/sh\",\"args\":[\"$call/tools.sh\",\"$call/tools.json\"]}}}"
fi
claude --print --resume "$call/conversation.jsonl" --no-session-persistence \
    --input-format stream-json --output-format stream-json --verbose --include-partial-messages \
    --system-prompt-file "$call/system.txt" --tools "" --strict-mcp-config --disable-slash-commands --restricted \
    --setting-sources "" --settings '{"permissions":{"deny":["Read"]}}' --permission-mode dontAsk --max-turns 1 \
    "$@" < /dev/null 3<&- &
claude=$!
cat <&3 > /dev/null &
input=$!
exec 3<&-
# The server gives a call up by ending its connection. A cluster then kills this script and nothing that it started,
# without closing their input, and a plain container runtime does the opposite. Either one ends the call.
{
    while kill -0 $$ && kill -0 "$input"; do sleep 1; done
    kill "$claude" "$input"
    while kill -0 "$claude"; do sleep 1; done
    rm -rf "$call"
} > /dev/null 2>&1 &
watch=$!
wait "$claude"
status=$?
kill "$watch" "$input" 2> /dev/null
exit "$status"
