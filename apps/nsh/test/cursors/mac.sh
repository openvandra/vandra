#!/bin/bash
# In a disposable source copy after prepare. Keep the reader out
# of application builds. Use the test window's mouse, never the system mouse.
set -eu
: "${CI:?Run in a disposable CI checkout}"
d=test/cursors
lib=ext/vandra-mobile/src
entries="CursorProbe ViewGallery SessionSwitchProbe BrowserClientProbe SentImagesProbe GuestQueueProbe"
[ ! -e CursorReadOnly.tsx ] && [ ! -e CursorSampler.ts ] && [ ! -e cursor-window.test.ts ] || exit 2
backup=$(mktemp -d .cursor.XXXXXX)
cp "$lib/SaveFile.swift" "$lib/lib.rs" "$backup/"
for entry in $entries; do cp "$entry.tsx" "$backup/"; done
restore() {
  cp "$backup/SaveFile.swift" "$backup/lib.rs" "$lib/"
  cp "$backup/"*.tsx .
  rm -f CursorReadOnly.tsx CursorSampler.ts cursor-window.test.ts
  rm -f "$backup/SaveFile.swift" "$backup/lib.rs" "$backup/"*.tsx
  rmdir "$backup"
}
trap restore EXIT
cat "$d/read.swift" >> "$lib/SaveFile.swift"
cat "$d/read.rs" >> "$lib/lib.rs"
sed -i '' '/registry.module::<FileSave>();/a\
    registry.module::<CursorSample>();
' "$lib/lib.rs"
cat > CursorSampler.ts <<'TS'
import { CursorSample } from "vandra-mobile";
import { Storage } from "nsh";
let sequence = 0;
const recent: number[] = [];
async function sample() {
  const value = await CursorSample.read();
  recent.push(value);
  if (recent.length > 100) recent.shift();
  await Storage.setItem("cursor-sample", JSON.stringify([++sequence, value, recent]));
  setTimeout(sample, 30);
}
setTimeout(sample, 50);
TS
for entry in $entries; do
  echo 'import "./CursorSampler.ts";' >> "$entry.tsx"
done
python3 - <<'PYTHON'
from pathlib import Path
import json, re
# The standalone fixture omits the viewer. Supply the same open capability
# as the application without touching the system's image viewer.
images = Path("SentImagesProbe.tsx")
body = images.read_text()
target = '<Conversation client={client} snapshot={state()} />'
assert target in body
images.write_text('import { OpenTranscriptImage } from "./src/views/OpenTranscriptImage.ts";\n' +
    body.replace(target, '<OpenTranscriptImage.Provider value={() => void Storage.setItem("image-action", "open")}>' +
        target + '</OpenTranscriptImage.Provider>'))
guest = Path("GuestQueueProbe.tsx").read_text()
assert 'ShareLevel.MESSAGE' in guest
Path("CursorReadOnly.tsx").write_text(guest.replace("ShareLevel.MESSAGE", "ShareLevel.VIEW"))
gallery = Path("ViewGallery.tsx")
source = gallery.read_text()
pages = re.findall(r'testID="gallery-([a-z-]+)"', source)
pages.remove("width")
start = source.index('<If when={page() === "project-defaults"}')
end = source.rindex('</View>')
# A neutral strip outside the page lets each action start from a fresh hit.
strip = '<View testID="cursor-rest" class="h-2 shrink-0" />'
surface = '<View class="flex-1 min-h-0" testID="cursor-surface">' + source[start:end] + '</View>'
gallery.write_text(source[:start] + strip + surface + source[end:])
test = Path("test/cursors/window.check.ts").read_text()
Path("cursor-window.test.ts").write_text(test.replace("declare const galleryPages: string[];", "const galleryPages = " + json.dumps(pages) + ";"))
PYTHON
nsh test cursor-window.test.ts --target macos
