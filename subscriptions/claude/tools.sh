# An MCP server that only lists the tools of a session: tools.sh <file with the answer to tools/list>. Nothing is ever
# called here, because the session runs its tools itself.
while IFS= read -r line; do
    id="$(printf '%s' "$line" | sed -n 's/.*"id":\("[^"]*"\|[0-9][0-9]*\).*/\1/p')"
    [ -n "$id" ] || continue
    case "$line" in
    *'"method":"initialize"'*)
        printf '{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":"2025-11-25","capabilities":{"tools":{}},"serverInfo":{"name":"session","version":"1"}}}\n' "$id" ;;
    *'"method":"tools/list"'*)
        printf '{"jsonrpc":"2.0","id":%s,"result":' "$id"
        cat "$1"
        printf '}\n' ;;
    *)
        printf '{"jsonrpc":"2.0","id":%s,"error":{"code":-32601,"message":"not served"}}\n' "$id" ;;
    esac
done
