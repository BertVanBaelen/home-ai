"""Sign only the two native outputs from this workflow run, never a user-supplied URL."""
import base64
import hashlib
import json
import os
from pathlib import Path
import re
import subprocess
import tempfile


def sign():
    private = os.environ.pop("ENGINE_SIGNING_KEY").encode()
    public = subprocess.check_output(["openssl", "pkey", "-pubout", "-outform", "DER"], input=private)
    if base64.b64encode(public).decode() != os.environ["ENGINE_PUBLIC_KEY"]:
        raise ValueError("engine signing key does not match the app public key")
    build = int(os.environ["GITHUB_RUN_NUMBER"])
    output = Path("release")
    output.mkdir()
    with tempfile.TemporaryDirectory() as temporary:
        key = Path(temporary, "key.pem")
        key.write_bytes(private)
        message = Path(temporary, "manifest")
        for arch, machine in (("amd64", 62), ("arm64", 183)):
            source = Path("dist", "engine-" + arch)
            version = re.search(r"version: (\d+\.\d+\.\d+) \(", (source / "version.txt").read_text())
            binary = (source / "llama-server").read_bytes()
            if (not version or not 64 <= len(binary) <= 256 << 20 or binary[:6] != b"\x7fELF\x02\x01"
                    or int.from_bytes(binary[18:20], "little") != machine):
                raise ValueError(f"invalid native build: {arch}")
            license_text = (source / "LICENSE.txt").read_bytes()
            if arch == "amd64":
                release_version = version[1]
                (output / "LICENSE.txt").write_bytes(license_text)
            elif version[1] != release_version or license_text != (output / "LICENSE.txt").read_bytes():
                raise ValueError("native builds disagree")
            payload = json.dumps(dict(format=1, version=version[1], arch=arch, build=build,
                                      size=len(binary), sha256=hashlib.sha256(binary).hexdigest())).encode()
            message.write_bytes(payload)
            signature = subprocess.check_output(["openssl", "pkeyutl", "-sign", "-rawin",
                                                 "-inkey", str(key), "-in", str(message)])
            if len(signature) != 64:
                raise ValueError("expected an Ed25519 signature")
            asset = output / ("llama-server-linux-" + arch)
            asset.write_bytes(binary)
            asset.with_suffix(".json").write_text(json.dumps(dict(
                payload=base64.b64encode(payload).decode(), signature=base64.b64encode(signature).decode())))


if __name__ == "__main__":
    sign()
