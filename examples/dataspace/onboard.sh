#!/usr/bin/env bash
# Onboards the example dataspace (docker compose up -d first) and publishes the weather dataset.
#   1. links the three Fafnir wallets and gets each agent a DataSpaceParticipant VC from Heimdall (OID4VCI)
#   2. connects consumer and provider both ways (GNAP + OID4VP)
#   3. registers the mock data service in the provider catalog: dataset, http+pull distribution,
#      an open "use" offer and the connector that pulls from http://data-service:8080/weather
#   4. widens the consumer's grant to that dataset
# Safe to run again: finished steps are skipped.
set -euo pipefail

AUTHORITY_URL="${AUTHORITY_URL:-http://127.0.0.1:${HEIMDALL_PORT:-1500}}"
PROVIDER_URL="${PROVIDER_URL:-http://127.0.0.1:${PROVIDER_PORT:-1200}}"
CONSUMER_URL="${CONSUMER_URL:-http://127.0.0.1:${CONSUMER_PORT:-1100}}"
MCP_URL="${MCP_URL:-http://127.0.0.1:${MCP_PORT:-8090}}"
# How the containers reach each other inside the compose network.
INTERNAL_AUTHORITY_URL="${INTERNAL_AUTHORITY_URL:-http://heimdall:1500}"
INTERNAL_PROVIDER_URL="${INTERNAL_PROVIDER_URL:-http://provider:1200}"
INTERNAL_CONSUMER_URL="${INTERNAL_CONSUMER_URL:-http://consumer:1100}"
DATA_SERVICE_URL="${DATA_SERVICE_URL:-http://data-service:8080/weather}"
# heimdall: credentials only from Heimdall (OID4VCI); local: a throwaway dev issuer signs them and they are
# stored straight into the wallets; auto: Heimdall first, local when Heimdall refuses (see README).
AUTHORITY_MODE="${AUTHORITY_MODE:-auto}"
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"

VC_TYPE="DataSpaceParticipant_jwt_vc_json"
DATASET_TITLE="Madrid daily weather"
# Fixed id so mcp-dsagent's rendering hint (MCPDS_TOOLS_VISUALIZATIONS in docker-compose.yaml) can name it.
DATASET_ID="${DATASET_ID:-urn:dataset:madrid-daily-weather}"
CATALOG_CONTEXT="https://w3id.org/eunomia/v1/catalog-context.jsonld"
CONNECTOR_CONTEXT="https://w3id.org/eunomia/v1/connector-context.jsonld"
ODRL_CONTEXT="http://www.w3.org/ns/odrl.jsonld"
TEMPLATE_NAME="example-weather-pull"
TEMPLATE_VERSION="1.0.0"

step() { printf '\n\033[1;34m==> %s\033[0m\n' "$*" >&2; }
ok()   { printf '\033[32m  ok\033[0m %s\n' "$*" >&2; }
info() { printf '\033[33m  --\033[0m %s\n' "$*" >&2; }
die()  { printf '\033[31m  error:\033[0m %s\n' "$*" >&2; exit 1; }

for bin in curl jq; do command -v "$bin" >/dev/null || die "$bin is required"; done

# api METHOD URL [BODY]: prints the body, fails on a non-2xx status.
api() {
    local method="$1" url="$2" body="${3:-}" out code
    out="$(mktemp)"
    if [[ -n "$body" ]]; then
        code=$(curl -sS -o "$out" -w '%{http_code}' --max-time 60 -X "$method" -H 'Content-Type: application/json' -d "$body" "$url") || {
            rm -f "$out"; die "$method $url: no answer (is the stack up?)"; }
    else
        code=$(curl -sS -o "$out" -w '%{http_code}' --max-time 60 -X "$method" "$url") || {
            rm -f "$out"; die "$method $url: no answer (is the stack up?)"; }
    fi
    if [[ ! "$code" =~ ^2 ]]; then
        printf '%s %s -> HTTP %s\n%s\n' "$method" "$url" "$code" "$(head -c 600 "$out")" >&2
        rm -f "$out"
        return 1
    fi
    cat "$out"; rm -f "$out"
}

wait_ready() {
    local name="$1" url="$2"
    for _ in $(seq 1 90); do
        curl -s -o /dev/null --max-time 3 "$url" && { ok "$name answers"; return 0; }
        sleep 2
    done
    die "$name ($url) is not answering; check 'docker compose ps' and 'docker compose logs $name'"
}

request_credential() {
    local name="$1" url="$2" did="$3"
    api POST "$url/api/v1/vc-request/beg" "$(jq -n --arg url "$INTERNAL_AUTHORITY_URL/api/v1/gate/access" \
        --arg id "$AUTH_DID" --arg vc "$VC_TYPE" \
        '{url: $url, id: $id, nick: "authority", vc_type: $vc, method: "cert", auto: true}')" >/dev/null || return 1
    for _ in $(seq 1 30); do
        wallet_has_vc "$name" "$did" && { ok "$name got a DataSpaceParticipant credential from Heimdall"; return 0; }
        sleep 1
    done
    info "$name: the credential request to Heimdall did not finish"
    return 1
}

# wallet_api SERVICE METHOD PATH [BODY]: calls a Fafnir wallet from inside its container (wallets are not published).
wallet_api() {
    local svc="$1" method="$2" path="$3" body="${4:-}"
    if [[ "$method" == POST ]]; then
        docker compose -f "$SCRIPT_DIR/docker-compose.yaml" exec -T "$svc" \
            wget -qO- --header='Content-Type: application/json' --post-data="$body" "http://127.0.0.1:7001$path"
    else
        docker compose -f "$SCRIPT_DIR/docker-compose.yaml" exec -T "$svc" wget -qO- "http://127.0.0.1:7001$path"
    fi
}

# Prints a jwt_vc_json DataSpaceParticipant VC (VC DM 1.1, RS256) for holder $2, nickname $3, signed with key $1.
local_vc() {
    python3 -I - "$1" "$2" "$3" <<'PY'
import base64, datetime, json, subprocess, sys, time, uuid
key_pem, holder, nickname = sys.argv[1:4]
b64 = lambda b: base64.urlsafe_b64encode(b).rstrip(b'=').decode()
mod = subprocess.check_output(['openssl', 'rsa', '-in', key_pem, '-noout', '-modulus'],
                              stderr=subprocess.DEVNULL).decode().strip().split('=')[1]
jwk = {"e": "AQAB", "kty": "RSA", "n": b64(bytes.fromhex(mod))}
issuer = "did:jwk:" + b64(json.dumps(jwk, separators=(',', ':'), sort_keys=True).encode())
now = int(time.time()); exp = now + 365 * 86400; vc_id = "urn:uuid:" + str(uuid.uuid4())
iso = lambda t: datetime.datetime.fromtimestamp(t, datetime.timezone.utc).strftime('%Y-%m-%dT%H:%M:%SZ')
header = {"alg": "RS256", "typ": "JWT", "kid": issuer + "#0"}
payload = {"iss": issuer, "sub": holder, "jti": vc_id, "nbf": now - 60, "iat": now - 60, "exp": exp,
           "vc": {"@context": ["https://www.w3.org/2018/credentials/v1"], "id": vc_id,
                  "type": ["VerifiableCredential", "DataSpaceParticipant"], "issuer": issuer,
                  "issuanceDate": iso(now - 60), "validFrom": iso(now - 60), "validUntil": iso(exp),
                  "credentialSubject": {"id": holder, "nickname": nickname}}}
enc = lambda o: b64(json.dumps(o, separators=(',', ':')).encode())
signing_input = enc(header) + '.' + enc(payload)
sig = subprocess.check_output(['openssl', 'dgst', '-sha256', '-sign', key_pem], input=signing_input.encode())
print(signing_input + '.' + b64(sig))
PY
}

# Whether the wallet of $1 holds a DataSpaceParticipant VC for DID $2.
wallet_has_vc() {
    wallet_api "$1-wallet" GET /vcs/all 2>/dev/null | jq -e --arg d "$2" \
        'any(.[]?; .vc_type == "DataSpaceParticipant" and .holder_did == $d)' >/dev/null 2>&1
}

# Stores a locally issued DataSpaceParticipant VC in the wallet of $1 (provider|consumer), holder DID $2.
local_credential() {
    local name="$1" did="$2" key
    command -v openssl >/dev/null && command -v python3 >/dev/null || die "local issuance needs openssl and python3"
    key="$(mktemp)"
    (umask 077 && openssl genpkey -algorithm RSA -pkeyopt rsa_keygen_bits:2048 -out "$key" 2>/dev/null)
    wallet_api "$name-wallet" POST /vcs/store "$(jq -n --arg j "$(local_vc "$key" "$did" "$name")" '{vc_body: $j}')" >/dev/null \
        || { rm -f "$key"; die "could not store the VC in the $name wallet"; }
    rm -f "$key"
    ok "$name wallet holds a DataSpaceParticipant VC from the local dev issuer"
}

credential() {
    local name="$1" url="$2" did="$3"
    if wallet_has_vc "$name" "$did"; then
        info "$name wallet already holds a DataSpaceParticipant VC"
        return 0
    fi
    case "$AUTHORITY_MODE" in
        heimdall) request_credential "$name" "$url" "$did" || die "$name: Heimdall did not issue the credential" ;;
        local) local_credential "$name" "$did" ;;
        *) request_credential "$name" "$url" "$did" || {
               info "Heimdall refused (the published heimdall:latest predates the agents' GNAP signatures, see README);"
               info "falling back to the local dev issuer (AUTHORITY_MODE=heimdall to fail instead)"
               local_credential "$name" "$did"; } ;;
    esac
}

connect_peer() {
    local from_name="$1" from_url="$2" to_name="$3" to_url="$4" to_did="$5" status=""
    if api GET "$from_url/api/v1/peer-connection/request/all" | jq -e --arg id "$to_did" \
        'any(.items[]?; .participant_id == $id and .status == "Approved" and (.final_token // "") != "")' >/dev/null; then
        info "$from_name already connected to $to_name"
        return 0
    fi
    api POST "$from_url/api/v1/peer-connection/connect" "$(jq -n --arg id "$to_did" --arg nick "$to_name" \
        --arg url "$to_url/api/v1/gate/access" \
        '{id: $id, nick: $nick, url: $url, actions: ["talk"], visibility: "Public", auto: true}')" >/dev/null
    for _ in $(seq 1 30); do
        status=$(api GET "$from_url/api/v1/peer-connection/request/all" | jq -r --arg id "$to_did" \
            '[.items[]? | select(.participant_id == $id)] | sort_by(.created_at) | last | .status // empty')
        [[ "$status" == "Approved" ]] && { ok "$from_name -> $to_name connected"; return 0; }
        [[ "$status" == "Rejected" ]] && die "$to_name rejected the connection from $from_name"
        sleep 1
    done
    die "$from_name -> $to_name: no approved grant (last status: ${status:-none})"
}

step "0. Waiting for the services"
wait_ready heimdall "$AUTHORITY_URL/.well-known/did.json"
wait_ready provider "$PROVIDER_URL/.well-known/dspace-version"
wait_ready consumer "$CONSUMER_URL/.well-known/dspace-version"

step "1. Linking wallets"
for entry in "heimdall|$AUTHORITY_URL" "provider|$PROVIDER_URL" "consumer|$CONSUMER_URL"; do
    name="${entry%%|*}"; url="${entry#*|}"
    if api POST "$url/api/v1/wallet/link" >/dev/null 2>&1; then
        ok "$name wallet linked"
    else
        info "$name wallet link refused (already linked on a previous run)"
    fi
done

AUTH_DID=$(api GET "$AUTHORITY_URL/.well-known/did.json" | jq -r '.id')
PROVIDER_DID=$(api GET "$PROVIDER_URL/.well-known/did.json" | jq -r '.id')
CONSUMER_DID=$(api GET "$CONSUMER_URL/.well-known/did.json" | jq -r '.id')
[[ "$AUTH_DID" == did:* && "$PROVIDER_DID" == did:* && "$CONSUMER_DID" == did:* ]] || die "could not read the DIDs"
ok "DIDs: heimdall ${AUTH_DID:0:24}..., provider ${PROVIDER_DID:0:24}..., consumer ${CONSUMER_DID:0:24}..."

step "2. DataSpaceParticipant credentials (mode: $AUTHORITY_MODE)"
credential consumer "$CONSUMER_URL" "$CONSUMER_DID"
credential provider "$PROVIDER_URL" "$PROVIDER_DID"

step "3. Peer connections (GNAP + OID4VP)"
connect_peer consumer "$CONSUMER_URL" provider "$INTERNAL_PROVIDER_URL" "$PROVIDER_DID"
connect_peer provider "$PROVIDER_URL" consumer "$INTERNAL_CONSUMER_URL" "$CONSUMER_DID"

step "4. Publishing the weather dataset in the provider catalog"
if api GET "$PROVIDER_URL/api/v1/catalog-agent/datasets/$DATASET_ID" >/dev/null 2>&1; then
    info "dataset already published: $DATASET_ID"
else
    if ! api GET "$PROVIDER_URL/api/v1/connector/templates" | jq -e --arg n "$TEMPLATE_NAME" \
        'any((.items // .)[]?; .name == $n)' >/dev/null 2>&1; then
        api POST "$PROVIDER_URL/api/v1/connector/templates" "$(jq -n --arg ctx "$CONNECTOR_CONTEXT" \
            --arg name "$TEMPLATE_NAME" --arg ver "$TEMPLATE_VERSION" '{
              "@context": $ctx, "@type": "ConnectorTemplate", "name": $name, "version": $ver,
              "description": "HTTP GET pull from an internal data service, no upstream credentials",
              "authentication": {"type": "NO_AUTH"},
              "interaction": {"mode": "PULL", "dataAccess": {"protocol": "HTTP", "urlTemplate": "{{__ACCESS_URL__}}",
                  "method": ["GET"], "headers": {}, "bodyTemplate": ""}},
              "parameters": [{"paramType": "STRING", "name": "ACCESS_URL", "title": "Access URL", "required": true}]
            }')" >/dev/null
        ok "connector template $TEMPLATE_NAME@$TEMPLATE_VERSION registered"
    fi

    CATALOG_ID=$(api GET "$PROVIDER_URL/api/v1/catalog-agent/catalogs/main" | jq -r '.["@id"]')
    SERVICE_ID=$(api GET "$PROVIDER_URL/api/v1/catalog-agent/data-services/main" | jq -r '.["@id"]')

    api POST "$PROVIDER_URL/api/v1/catalog-agent/datasets" "$(jq -n --arg ctx "$CATALOG_CONTEXT" \
        --arg id "$DATASET_ID" --arg cat "$CATALOG_ID" --arg title "$DATASET_TITLE" '{
          "@context": $ctx, "@type": "Dataset", "@id": $id, "inCatalog": $cat,
          "title": {"en": $title},
          "description": {"en": "Synthetic daily weather for Madrid (100 days from 2026-06-01): mean, max and min temperature in °C, rain in mm, relative humidity in % and wind in km/h. Rows are JSON objects keyed by date."},
          "keyword": ["weather", "madrid", "temperature", "rain", "daily"]
        }')" >/dev/null
    ok "dataset $DATASET_ID"

    DISTRIBUTION_ID=$(api POST "$PROVIDER_URL/api/v1/catalog-agent/distributions" "$(jq -n --arg ctx "$CATALOG_CONTEXT" \
        --arg svc "$SERVICE_ID" --arg ds "$DATASET_ID" '{
          "@context": $ctx, "@type": "Distribution", "title": {"en": "Weather rows (JSON, HTTP pull)"},
          "accessService": [$svc], "ofDataset": $ds, "format": "http+pull"
        }')" | jq -r '.["@id"]')
    ok "distribution $DISTRIBUTION_ID (http+pull)"

    api POST "$PROVIDER_URL/api/v1/catalog-agent/odrl-policies" "$(jq -n --arg ctx "$ODRL_CONTEXT" --arg ds "$DATASET_ID" '{
          "odrlOffer": {"@context": $ctx, "@type": "Offer", "permission": [{"action": "use", "constraint": []}]},
          "entityId": $ds, "entityType": "Dataset", "description": "Open use for the example dataspace"
        }')" >/dev/null
    ok "offer: use, no constraints"

    INSTANCE_ID=$(api POST "$PROVIDER_URL/api/v1/connector/instances" "$(jq -n --arg ctx "$CONNECTOR_CONTEXT" \
        --arg name "$TEMPLATE_NAME" --arg ver "$TEMPLATE_VERSION" --arg dist "$DISTRIBUTION_ID" --arg url "$DATA_SERVICE_URL" '{
          "@context": $ctx, "@type": "ConnectorInstance", "templateName": $name, "templateVersion": $ver,
          "distributionId": $dist, "parameters": {"ACCESS_URL": $url}
        }')" | jq -r '.id')
    ok "connector instance $INSTANCE_ID -> $DATA_SERVICE_URL"
fi

step "5. Consumer access to the dataset (GNAP4DS: the grant must name each dataset it reads)"
GRANT_ID=$(api GET "$CONSUMER_URL/api/v1/peer-connection/request/all" | jq -r --arg d "$PROVIDER_DID" \
    '[.items[]? | select(.participant_id == $d and .status == "Approved")] | sort_by(.created_at) | last | .id // empty')
[[ -n "$GRANT_ID" ]] || die "the consumer has no approved grant towards the provider"
for _ in $(seq 1 30); do
    pending=$(api POST "$CONSUMER_URL/api/v1/peer-connection/request/$GRANT_ID/access" \
        "$(jq -n --arg ds "$DATASET_ID" '{dataset: $ds}')" | jq -r '.pending')
    [[ "$pending" == "false" ]] && break
    sleep 1
done
[[ "$pending" == "false" ]] || die "the provider did not widen the grant to $DATASET_ID"
ok "consumer grant covers $DATASET_ID"

step "6. Checking what mcp-dsagent will see"
if curl -s -o /dev/null --max-time 3 "$MCP_URL/ui/"; then
    ok "mcp-dsagent console: $MCP_URL/ui/"
else
    info "mcp-dsagent is not answering on $MCP_URL yet (docker compose logs mcp-dsagent)"
fi

printf '\n\033[1;32mDataspace ready.\033[0m MCP endpoint: %s/mcp (Bearer token: MCPDS_TOKEN, see README)\n' "$MCP_URL" >&2
