#!/bin/sh
# Builds dist/Rinse.app (Apple silicon and Intel). On a Mac this needs Go and the
# Xcode command line tools; on Linux it needs Go, zip and rcodesign.
set -eu
cd "$(dirname "$0")"
app=dist/Rinse.app
tmp=$(mktemp -d); trap 'rm -rf "$tmp"' EXIT
rm -rf "$app" dist/Rinse.zip
mkdir -p "$app/Contents/MacOS" "$app/Contents/Resources"
export CGO_ENABLED=0 GOOS=darwin
GOARCH=arm64 go build -trimpath -ldflags="-s -w" -o "$tmp/arm64" . & a=$!
GOARCH=amd64 go build -trimpath -ldflags="-s -w" -o "$tmp/amd64" . & b=$!
wait $a; wait $b
cp packaging/Info.plist "$app/Contents/"
cp packaging/Rinse.icns "$app/Contents/Resources/"
if command -v codesign >/dev/null; then
  lipo -create -output "$app/Contents/MacOS/Rinse" "$tmp/arm64" "$tmp/amd64"
  codesign --force --sign "${SIGN_IDENTITY:--}" "$app"
  ditto -c -k --keepParent "$app" dist/Rinse.zip
else
  rcodesign macho-universal-create --output "$app/Contents/MacOS/Rinse" "$tmp/arm64" "$tmp/amd64"
  chmod 755 "$app/Contents/MacOS/Rinse"
  rcodesign sign "$app"
  (cd dist && zip -qry Rinse.zip Rinse.app)
fi
echo "Built $app"
