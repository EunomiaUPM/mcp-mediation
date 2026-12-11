#!/usr/bin/env bash
# Zero-authority onboarding between the dev provider (:1200) and consumer (:1100) ds-agents.
# Adapted from ds-protocol/examples/scripts/onboard.sh for agents running on the host.
#
# Without heimdall, a local "dev authority" (an RSA did:jwk whose key lives next to this script)
# issues each agent a DataSpaceParticipant VC, stored straight into its Fafnir wallet; the
# verifier has no trusted-issuer list yet, so any non-holder issuer is accepted.
set -euo pipefail

PROVIDER_URL="${PROVIDER_URL:-http://127.0.0.1:1200}"
CONSUMER_URL="${CONSUMER_URL:-http://127.0.0.1:1100}"
PROVIDER_WALLET="${PROVIDER_WALLET:-http://127.0.0.1:7002}"
CONSUMER_WALLET="${CONSUMER_WALLET:-http://127.0.0.1:7001}"
DS_PROTOCOL="${DS_PROTOCOL:-$HOME/Desktop/ds-protocol}"
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
AUTHORITY_KEY="${DEV_AUTHORITY_KEY:-$SCRIPT_DIR/.dev-authority.key.pem}"

api() {
    local method="$1" url="$2" body="${3:-}" tmp code
    tmp="$(mktemp)"
    if [[ -n "$body" ]]; then
        code=$(curl -sS -o "$tmp" -w "%{http_code}" -X "$method" -H "Content-Type: application/json" -d "$body" "$url")
    else
        code=$(curl -sS -o "$tmp" -w "%{http_code}" -X "$method" "$url")
    fi
    if [[ "$code" -ge 400 ]]; then
        echo "HTTP $code on $method $url: $(cat "$tmp")" >&2
        rm -f "$tmp"
        return 1
    fi
    cat "$tmp"
    rm -f "$tmp"
}

# The vault reads <name> before <name>.example: the GNAP cert must hold the signing key's public key.
check_vault() {
    local dir="$DS_PROTOCOL/static/vault/$1/secrets" cert key
    [[ -d "$dir" ]] || return 0
    cert="$dir/cert.json"; [[ -f "$cert" ]] || cert="$cert.example"
    key="$dir/private_key.json"; [[ -f "$key" ]] || key="$key.example"
    if [[ "$(jq -r .inner "$cert" | openssl x509 -noout -pubkey | openssl md5)" != \
          "$(jq -r .pem "$key" | openssl pkey -pubout | openssl md5)" ]]; then
        echo "  $1: $cert does not match $key; GNAP signatures will be rejected" >&2
        return 1
    fi
    echo "  $1 vault cert/key pair OK"
}

# Prints a jwt_vc_json DataSpaceParticipant VC (VC DM 1.1, RS256) for holder $1, nickname $2.
issue_vc() {
    python3 -I - "$AUTHORITY_KEY" "$1" "$2" <<'EOF'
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
EOF
}

ensure_participant_vc() {
    local wallet="$1" did="$2" nick="$3"
    if api GET "$wallet/vcs/all" | jq -e --arg d "$did" \
        'any(.[]; .vc_type == "DataSpaceParticipant" and .holder_did == $d)' >/dev/null; then
        echo "  $nick wallet already holds a DataSpaceParticipant VC"
        return 0
    fi
    api POST "$wallet/vcs/store" "$(jq -n --arg j "$(issue_vc "$did" "$nick")" '{vc_body: $j}')" >/dev/null
    echo "  DataSpaceParticipant VC stored in $nick wallet"
}

wait_token() {
    local caller="$1" did="$2" token
    for _ in $(seq 1 60); do
        token=$(api GET "$caller/api/v1/peer-connection/request/all" | jq -r --arg d "$did" \
            '.items[] | select(.participant_id == $d and .status == "Approved") | .final_token // empty' | head -n1)
        [[ -n "$token" ]] && { printf '%s' "$token"; return 0; }
        sleep 1
    done
    echo "Timed out waiting for an approved GNAP token towards $did" >&2
    return 1
}

connect() {
    local from="$1" to_url="$2" to_did="$3" nick="$4"
    if api GET "$from/api/v1/peer-connection/request/all" | jq -e --arg d "$to_did" \
        'any(.items[]; .participant_id == $d and .status == "Approved")' >/dev/null; then
        echo "  $nick already reachable from $from"
        return 0
    fi
    api POST "$from/api/v1/peer-connection/connect" "$(jq -n --arg id "$to_did" --arg n "$nick" --arg u "$to_url/api/v1/gate/access" \
        '{id: $id, nick: $n, url: $u, actions: ["talk"], visibility: "Public", auto: true}')" >/dev/null
    wait_token "$from" "$to_did" >/dev/null
    echo "  $nick reachable from $from"
}

echo "0. Checking the vault signing material"
check_vault provider
check_vault consumer

echo "1. Linking wallets and issuing dev-authority DataSpaceParticipant VCs"
for url in "$PROVIDER_URL" "$CONSUMER_URL"; do
    api POST "$url/api/v1/wallet/link" '{}' >/dev/null 2>&1 || echo "  wallet already linked at $url"
done
[[ -f "$AUTHORITY_KEY" ]] || (umask 077 && openssl genpkey -algorithm RSA -pkeyopt rsa_keygen_bits:2048 -out "$AUTHORITY_KEY" 2>/dev/null)

PROVIDER_DID=$(api GET "$PROVIDER_URL/.well-known/did.json" | jq -r '.id')
CONSUMER_DID=$(api GET "$CONSUMER_URL/.well-known/did.json" | jq -r '.id')
echo "  provider DID: ${PROVIDER_DID:0:40}..."
echo "  consumer DID: ${CONSUMER_DID:0:40}..."
ensure_participant_vc "$PROVIDER_WALLET" "$PROVIDER_DID" provider
ensure_participant_vc "$CONSUMER_WALLET" "$CONSUMER_DID" consumer

echo "2. GNAP + OID4VP peer connections"
connect "$CONSUMER_URL" "$PROVIDER_URL" "$PROVIDER_DID" provider
connect "$PROVIDER_URL" "$CONSUMER_URL" "$CONSUMER_DID" consumer
echo "Onboarding complete"
