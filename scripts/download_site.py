#!/usr/bin/env python3
"""Stage a static Jand download mirror from the two release builds."""
import argparse
import datetime
import json
from pathlib import Path
import re
import shutil
from string import Template
import tarfile
import zipfile

from release import write_installers
from runtime_manifest import TARGETS, digest

ROOT = Path(__file__).resolve().parents[1]
ORIGINS = {"cn": "https://jand.zhou-wei.com", "global": "https://jand-global.zhou-wei.com"}
LANGUAGES = {"cn": "zh-CN", "global": "en"}
NAMES = {"cn": "国内版 · 中文", "global": "International · English"}
LABELS = {
    "darwin-arm64": "macOS · Apple Silicon", "darwin-x64": "macOS · Intel",
    "win32-x64": "Windows · x64", "linux-x64": "Linux · x64", "linux-arm64": "Linux · ARM64",
}


def write_json(path, data):
    path.write_text(json.dumps(data, indent=2, ensure_ascii=False) + "\n", encoding="utf-8")


def build_edition(source, dest, edition, version):
    dest.mkdir(parents=True)
    sums = {}
    for line in (source / "SHA256SUMS.txt").read_text().splitlines():
        checksum, name = line.split()
        if Path(name).name != name or name in sums or not re.fullmatch("[0-9a-f]{64}", checksum):
            raise ValueError(f"Invalid checksum entry: {name}")
        if digest((source / name).read_bytes()) != checksum:
            raise ValueError(f"Archive checksum mismatch: {name}")
        shutil.copyfile(source / name, dest / name)
        sums[name] = checksum
    files = []
    for target, (platform, goos, arch) in TARGETS.items():
        windows = goos == "windows"
        folder = f"jand-{version}-{platform}-{arch}"
        name = folder + (".zip" if windows else ".tar.gz")
        binary = "jand.exe" if windows else "jand"
        if windows:
            with zipfile.ZipFile(dest / name) as a:
                info = json.loads(a.read(f"{folder}/BUILD-INFO.json"))
                data = a.read(f"{folder}/{binary}")
        else:
            with tarfile.open(dest / name, "r:gz") as a:
                info = json.load(a.extractfile(f"{folder}/BUILD-INFO.json"))
                data = a.extractfile(f"{folder}/{binary}").read()
        expected = dict(version=version, edition=edition, language=LANGUAGES[edition],
                        default_relay=ORIGINS[edition], goos=goos, goarch=arch,
                        command=binary, binary_sha256=digest(data))
        if any(info.get(key) != value for key, value in expected.items()):
            raise ValueError(f"Embedded build information differs from {edition}/{name}")
        binary_path = f"bin/{platform}-{arch}/{binary}"
        raw = dest / binary_path
        raw.parent.mkdir(parents=True)
        raw.write_bytes(data)
        raw.chmod(0o755)
        sums[binary_path] = info["binary_sha256"]
        files.append(dict(target=target, archive=name, sha256=sums[name],
                          size=(dest / name).stat().st_size, binary=binary_path,
                          binary_sha256=info["binary_sha256"], binary_size=len(data),
                          source_revision=info["source_revision"]))
    (dest / "SHA256SUMS.txt").write_text(
        "".join(f"{value}  {name}\n" for name, value in sums.items()), encoding="utf-8")
    write_json(dest / "manifest.json", dict(version=version, edition=edition,
               language=LANGUAGES[edition], default_relay=ORIGINS[edition], artifacts=files))
    return files


def edition_section(site, edition, version, files):
    en = site == "global"
    prefix = f"./jand/v{version}/{edition}"
    installer = f"{ORIGINS[site]}/downloads/install/{edition}/install"
    rows = []
    for item in files:
        rows.append(f'<tr><th scope="row">{LABELS[item["target"]]}</th>'
                    f'<td><a download href="{prefix}/{item["archive"]}">'
                    f'{".zip" if item["archive"].endswith(".zip") else ".tar.gz"}</a></td>'
                    f'<td><a download href="{prefix}/{item["binary"]}">{Path(item["binary"]).name}</a></td></tr>')
    relay = "Default relay" if en else "默认中继"
    install = "Install from a terminal" if en else "从终端安装"
    platform = "Platform" if en else "平台"
    archive = "With guides" if en else "含说明的压缩包"
    binary = "Executable" if en else "可执行文件"
    return f'''<section id="{edition}"><h2 lang="{LANGUAGES[edition]}">{NAMES[edition]}</h2>
<p>{relay} · <code>{ORIGINS[edition]}</code></p>
<table><thead><tr><th scope="col">{platform}</th><th scope="col">{archive}</th><th scope="col">{binary}</th></tr></thead>
<tbody>{''.join(rows)}</tbody></table>
<details><summary>{install}</summary><p>macOS / Linux</p><pre><code>curl -fsSL {installer}.sh | sh</code></pre>
<p>Windows PowerShell</p><pre><code>irm {installer}.ps1 | iex</code></pre></details>
<div class="links"><a href="{prefix}/SHA256SUMS.txt">SHA-256</a><a href="{prefix}/manifest.json">Manifest</a></div></section>'''


def build_site(args):
    site, version, output = args.site, args.version, args.out
    if not re.fullmatch(r"[0-9]+\.[0-9]+\.[0-9]+(?:-[A-Za-z0-9.-]+)?", version):
        raise ValueError("Expected a release version without a v prefix")
    other = "cn" if site == "global" else "global"
    order = [site, other]
    index = {"schema_version": 1, "artifacts": []}
    if args.previous_index:
        index = json.loads(args.previous_index.read_text())
        if index["schema_version"] != 1 or not isinstance(index["artifacts"], list):
            raise ValueError("Unsupported existing download index")
    output.mkdir(parents=True, exist_ok=True)
    if any(output.iterdir()):
        raise ValueError("Stage the site in an empty directory")
    additions, sections, revisions = [], [], set()
    for edition in order:
        subpath = f"jand/v{version}/{edition}"
        files = build_edition(args.packages / edition, output / subpath, edition, version)
        revisions.update(item["source_revision"] for item in files)
        inst = output / "install" / edition
        inst.mkdir(parents=True)
        write_installers(inst, edition=edition, version=version, origin=ORIGINS[site])
        for item in files:
            base = f"{ORIGINS[site]}/downloads/{subpath}/"
            additions.append(dict(kind="client", edition=edition, version=version,
                        target=item["target"], url=base + item["archive"], sha256=item["sha256"],
                        size=item["size"], binary_url=base + item["binary"],
                        binary_sha256=item["binary_sha256"], binary_size=item["binary_size"]))
        sections.append(edition_section(site, edition, version, files))
    if len(revisions) != 1 or not all(re.fullmatch(r"[0-9a-f]{40}", r) for r in revisions):
        raise ValueError("All published clients must come from the same Git revision")
    existing = {a["url"]: a for a in index["artifacts"]}
    for entry in additions:
        if entry["url"] in existing and existing[entry["url"]] != entry:
            raise ValueError("Fixed download URL already records different contents: " + entry["url"])
    index["artifacts"] = [a for a in additions if a["url"] not in existing] + index["artifacts"]
    index["updated"] = datetime.date.today().isoformat()
    write_json(output / "index.json", index)
    en = site == "global"
    tpl = Template((ROOT / "deploy/downloads.html").read_text())
    html = tpl.substitute(lang=LANGUAGES[site], other_lang=LANGUAGES[other], other_site=ORIGINS[other],
        title="Download Jand" if en else "下载 Jand", mirror_name="国内下载站" if en else "International mirror",
        intro=(f"v{version} · Choose your operating system and edition. Extract the archive and run jand setup. "
               "For a standalone macOS or Linux executable, run chmod +x jand first." if en else
               f"v{version} · 按系统和语言选择版本。解压后运行 jand setup。macOS 或 Linux 单独下载可执行文件时，先运行 chmod +x jand。"),
        nav="".join(f'<a href="#{e}" lang="{LANGUAGES[e]}">{NAMES[e]}</a>' for e in order),
        editions_label="Editions" if en else "发行版本", sections="\n".join(sections),
        index_label="Download index (JSON)" if en else "下载索引（JSON）")
    (output / "index.html").write_text(html, encoding="utf-8")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--packages", type=Path, required=True, help="Contains the cn/ and global/ release builds")
    parser.add_argument("--site", choices=ORIGINS, required=True)
    parser.add_argument("--version", required=True)
    parser.add_argument("--out", type=Path, required=True, help="Empty staging directory")
    parser.add_argument("--previous-index", type=Path, help="Preserve existing mirror entries")
    build_site(parser.parse_args())
