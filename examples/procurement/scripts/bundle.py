"""Build the Runtime frontend archive with content-addressed, immutable assets."""
import hashlib
import io
import json
from pathlib import Path
import sys
import tarfile


def bundle(target, project="procurement"):
    root = Path(__file__).resolve().parents[1] / "web"
    html = (root / "index.html").read_text(encoding="utf-8")
    files = {}
    assets = {}
    names = ["app.js", "app.css"]
    if project == "trade":
        html = html.replace('<script defer src="/app.js">', '<script defer src="/stock.js"></script>\n  <script defer src="/app.js">')
        names.append("stock.js")
    for name in names:
        data = (root / name).read_bytes()
        digest = hashlib.sha256(data).hexdigest()
        path = f"{digest[:16]}-{name}"
        files[path] = data
        assets[name] = {"file": path, "sha256": digest}
        html = html.replace(f'"/{name}"', f'"/{path}"')
    files["index.html"] = html.encode()
    files["asset-manifest.json"] = json.dumps({
        "contract_version": "domainry-asset-manifest-v1", "assets": assets
    }).encode()
    with tarfile.open(target, "w") as archive:
        for name, data in files.items():
            info = tarfile.TarInfo(name)
            info.size = len(data)
            archive.addfile(info, io.BytesIO(data))


if __name__ == "__main__":
    bundle(*sys.argv[1:])
