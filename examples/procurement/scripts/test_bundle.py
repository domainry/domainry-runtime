"""Check what the review page will actually load from each frontend archive."""
import hashlib
from html.parser import HTMLParser
import json
from pathlib import Path
import tarfile
import tempfile
import unittest

from bundle import bundle


class PageAssets(HTMLParser):
    def __init__(self):
        super().__init__()
        self.styles = []
        self.scripts = []

    def handle_starttag(self, tag, attrs):
        fields = dict(attrs)
        if tag == "link" and fields.get("rel") == "stylesheet":
            self.styles.append(fields.get("href"))
        if tag == "script":
            self.scripts.append(fields.get("src"))


class BundleTest(unittest.TestCase):
    def test_loaded_assets_match_source_and_manifest(self):
        web = Path(__file__).resolve().parents[1] / "web"
        for project, scripts in (("procurement", ["app.js"]), ("trade", ["stock.js", "app.js"])):
            with self.subTest(project=project), tempfile.TemporaryDirectory() as temp:
                target = Path(temp) / "frontend.tar"
                bundle(target, project)
                with tarfile.open(target) as archive:
                    manifest = json.load(archive.extractfile("asset-manifest.json"))
                    self.assertEqual("domainry-asset-manifest-v1", manifest["contract_version"])
                    files = ["index.html", "asset-manifest.json"]
                    expected = {}
                    for name in ["app.css", *scripts]:
                        raw = (web / name).read_bytes()
                        self.assertTrue(raw, name)
                        digest = hashlib.sha256(raw).hexdigest()
                        filename = f"{digest[:16]}-{name}"
                        files.append(filename)
                        expected[name] = {"file": filename, "sha256": digest}
                        self.assertEqual(raw, archive.extractfile(filename).read())
                    self.assertEqual(expected, manifest["assets"])
                    self.assertCountEqual(files, archive.getnames())
                    page = PageAssets()
                    page.feed(archive.extractfile("index.html").read().decode())
                    page.close()
                    self.assertEqual(["/" + expected["app.css"]["file"]], page.styles)
                    self.assertEqual(["/" + expected[name]["file"] for name in scripts], page.scripts)
