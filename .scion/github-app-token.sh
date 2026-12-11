#!/usr/bin/env bash
set -euo pipefail

: "${GITHUB_MIRROR_APP_PRIVATE_KEY:?Set the protected file secret with the app private key}"
: "${GITHUB_MIRROR_APP_ID:?Missing GitHub App ID}"
: "${GITHUB_MIRROR_INSTALLATION_ID:?Missing GitHub installation ID}"
[[ "$GITHUB_MIRROR_APP_ID" =~ ^[0-9]+$ && "$GITHUB_MIRROR_INSTALLATION_ID" =~ ^[0-9]+$ ]]
[[ -s "$GITHUB_MIRROR_APP_PRIVATE_KEY" ]]

base64url() {
  openssl base64 -A | tr '/+' '_-' | tr -d '='
}

now=$(date +%s)
header=$(printf '%s' '{"alg":"RS256","typ":"JWT"}' | base64url)
claims=$(printf '{"iat":%d,"exp":%d,"iss":"%s"}' "$((now - 60))" "$((now + 540))" "$GITHUB_MIRROR_APP_ID" | base64url)
signature=$(printf '%s' "$header.$claims" | openssl dgst -sha256 -sign "$GITHUB_MIRROR_APP_PRIVATE_KEY" | base64url)

printf 'Authorization: Bearer %s.%s.%s\n' "$header" "$claims" "$signature" |
  curl --silent --show-error --fail --max-time 45 --http1.1 --proto '=https' \
    --header @- --header 'Accept: application/vnd.github+json' --header 'Content-Type: application/json' \
    --data '{"repositories":["csgclaw"],"permissions":{"contents":"write","workflows":"write"}}' \
    "https://api.github.com/app/installations/$GITHUB_MIRROR_INSTALLATION_ID/access_tokens" |
  perl -MJSON::PP -0777 -ne '
    my $token = decode_json($_)->{token};
    die "GitHub did not return an installation token\n" unless defined($token) && $token =~ /\A\S+\z/;
    print $token;
  '
