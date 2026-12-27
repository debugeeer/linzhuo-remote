#!/bin/sh
set -eu
pid="$1" old="$2" new="$3" receipt="$4" version="$5"
record() {
  printf '%s %s\n' "$version" "$1" > "$receipt" || :
}
i=0
while kill -0 "$pid" 2>/dev/null; do
  if [ "$i" -ge 80 ]; then
    record exit-timeout
    exit 1
  fi
  sleep 0.2
  i=$((i + 1))
done

# Prepare on the destination volume. Move the original only after copying
# the entire bundle. Never overwrite or remove an unrelated .old backup.
swap='
set -eu
old="$1" new="$2"
work=$(/usr/bin/mktemp -d "$(/usr/bin/dirname "$old")/.linzhuo-install.XXXXXXXX")
cleanup() {
  if [ ! -e "$work/previous.app" ]; then
    /bin/rm -rf "$work"
  fi
}
trap cleanup EXIT
/usr/bin/ditto "$new" "$work/next.app"
/usr/bin/codesign --verify --strict "$work/next.app"
/bin/mv "$old" "$work/previous.app"
if ! /bin/mv "$work/next.app" "$old"; then
  /bin/mv "$work/previous.app" "$old"
  exit 1
fi
/bin/rm -rf "$work/previous.app"
'
# Pass executable text and paths separately. Quote each AppleScript argument
# for the shell, including names containing spaces and apostrophes.
if [ -w "$(/usr/bin/dirname "$old")" ] && [ -w "$old" ]; then
  record replacing
  if ! /bin/sh -c "$swap" linzhuo-swap "$old" "$new"; then
    record replace-failed
    [ ! -d "$old" ] || /usr/bin/open -n "$old"
    exit 1
  fi
else
  record authorizing
  if ! /usr/bin/osascript - "$swap" "$old" "$new" <<'EOF'
on run argv
  set swapScript to quoted form of (item 1 of argv)
  set oldApp to quoted form of (item 2 of argv)
  set newApp to quoted form of (item 3 of argv)
  do shell script "/bin/sh -c " & swapScript & " linzhuo-swap " & oldApp & " " & newApp with administrator privileges
end run
EOF
  then
    record authorization-failed
    [ ! -d "$old" ] || /usr/bin/open -n "$old"
    exit 1
  fi
fi
record opening
if ! /usr/bin/open -n "$old"; then
  record open-failed
  exit 1
fi
