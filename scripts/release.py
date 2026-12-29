"""Create the v0.1.0 source archive from an explicit list, without Git history."""
from pathlib import Path
from zipfile import ZIP_DEFLATED, ZipFile

ROOT = Path(__file__).resolve().parents[1]
NAME = "livue-0.1.0"
FILES = """
.dockerignore .env.example .github/workflows/ci.yml .gitignore
CONTRIBUTING.md Dockerfile LICENSE README.md THIRD_PARTY.md
compose.yaml compose.ipv6.yaml compose.lan.yaml go.mod mediamtx.yml
cmd/livue/cleanup.go cmd/livue/cleanup_test.go cmd/livue/lan_test.go
cmd/livue/main.go cmd/livue/main_test.go cmd/livue/origin.go
cmd/livue/origin_test.go cmd/livue/source.go cmd/livue/source_test.go cmd/livue/whep.go
docs/architecture.md docs/compatibility.md docs/lan.md docs/images/player.png docs/images/settings.png
scripts/release.py scripts/tailnet.py scripts/test_tailnet.py
ui/.gitignore ui/LICENSE.tailwindcss ui/input.css ui/package.json ui/package-lock.json
ui/LICENSE.shadcn-vue ui/index.html ui/vite.config.js
ui/src/main.js ui/src/App.vue ui/src/player.js ui/src/preferences.js ui/src/usePlayback.js ui/src/useAudioBoost.js
ui/src/components/Button.vue ui/src/components/ChannelList.vue ui/src/components/PlaybackSettings.vue
ui/tests/app.test.mjs ui/tests/player.test.mjs
""".split()


def main():
    dest = ROOT / "dist"
    dest.mkdir(exist_ok=True)
    archive = dest / (NAME + ".zip")
    temp = archive.with_suffix(".tmp")
    with ZipFile(temp, "w", ZIP_DEFLATED) as out:
        for rel in FILES:
            path = ROOT / rel
            if path.resolve() != path or not path.is_file():
                raise ValueError(f"Missing or linked file: {rel}")
            out.write(path, NAME + "/" + rel)
    temp.replace(archive)
    print(archive)


if __name__ == "__main__":
    main()
