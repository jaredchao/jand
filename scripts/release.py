#!/usr/bin/env python3
"""Build standalone client archives and an Ubuntu/Debian relay deployment kit."""
import argparse
import hashlib
import json
import os
from pathlib import Path
import re
import shutil
import subprocess
import time
import tarfile
import tempfile
from urllib.parse import urlsplit
import zipfile

ROOT = Path(__file__).resolve().parents[1]
TARGETS = [("darwin", "arm64", "macos"), ("darwin", "amd64", "macos"),
           ("windows", "amd64", "windows"), ("linux", "amd64", "linux"),
           ("linux", "arm64", "linux")]


def run(*args, **kwargs):
    return subprocess.check_output(args, cwd=ROOT, text=True, **kwargs).strip()


def dependencies():
    data = run("go", "list", "-deps", "-json", "./cmd/jand")
    decoder = json.JSONDecoder()
    modules = {}
    offset = 0
    while offset < len(data):
        while offset < len(data) and data[offset].isspace():
            offset += 1
        if offset >= len(data):
            break
        item, offset = decoder.raw_decode(data, offset)
        module = item.get("Module", {})
        if module and not module.get("Main"):
            modules[module["Path"]] = module
    return modules


def add_licenses(folder, modules, goroot):
    notices = folder / "licenses"
    notices.mkdir()
    shutil.copyfile(Path(goroot) / "LICENSE", notices / "Go-LICENSE.txt")
    for name, module in sorted(modules.items()):
        directory = Path(module["Dir"])
        source = next((directory / n for n in ["LICENSE", "LICENSE.txt", "LICENSE.md"] if (directory / n).is_file()), None)
        if source is None:
            raise RuntimeError(f"missing dependency license: {name}")
        shutil.copyfile(source, notices / (name.replace("/", "_") + "-LICENSE.txt"))


def sign_macos(binary, identity):
    """Developer ID signing. Must run BEFORE binary_sha256 is computed: signing
    rewrites the binary, so a hash taken earlier would not match what ships."""
    for step in (["codesign", "--force", "--sign", identity, "--options", "runtime",
                  "--timestamp", str(binary)],
                 ["codesign", "--verify", "--strict", str(binary)]):
        # Apple's timestamp service fails intermittently; a signature without a
        # trusted timestamp stops verifying once the certificate expires, so
        # retry rather than drop --timestamp.
        for attempt in range(4):
            result = subprocess.run(step, capture_output=True, text=True)
            if result.returncode == 0:
                break
            message = (result.stderr or result.stdout).strip()
            if "timestamp service is not available" in message and attempt < 3:
                time.sleep(3 * (attempt + 1))
                continue
            raise RuntimeError(
                f"{' '.join(step[:2])} failed for {binary.name} (exit {result.returncode}): {message}")


def notary_args(profile, keychain=None):
    args = ["--keychain-profile", profile]
    if keychain:
        args += ["--keychain", str(Path(keychain).expanduser())]
    return args


def notarize_macos(binary, profile, keychain=None):
    """Submit one executable for notarization. A bare executable cannot be
    stapled, so Gatekeeper checks the ticket online on first run."""
    with tempfile.TemporaryDirectory(prefix=".jand-notary-") as temp:
        bundle = Path(temp) / (binary.name + ".zip")
        for step in (["ditto", "-c", "-k", "--keepParent", str(binary), str(bundle)],
                     ["xcrun", "notarytool", "submit", str(bundle),
                      *notary_args(profile, keychain), "--wait"]):
            result = subprocess.run(step, capture_output=True, text=True)
            print((result.stdout or "").strip(), flush=True)
            if result.returncode != 0:
                raise RuntimeError(
                    f"{step[0]} failed for {binary.name} (exit {result.returncode}): "
                    f"{(result.stderr or result.stdout).strip()}")
            if "status: Accepted" in (result.stdout or "") or step[0] == "ditto":
                continue
            raise RuntimeError(
                f"notarization did not reach Accepted for {binary.name}: {(result.stdout or '').strip()}")


def archive(folder, target, windows=False):
    if windows:
        with zipfile.ZipFile(target, "w", zipfile.ZIP_DEFLATED) as output:
            for path in sorted(folder.rglob("*")):
                if path.is_file():
                    output.write(path, path.relative_to(folder.parent))
    else:
        with tarfile.open(target, "w:gz") as output:
            output.add(folder, arcname=folder.name)


def agent_doc(windows, relay, edition="cn"):
    """Render docs/AGENT.md for one platform: the Agent-facing counterpart to QUICKSTART."""
    exe = r".\jand.exe" if windows else "./jand"
    filename = "AGENT.en.md" if edition == "global" else "AGENT.md"
    text = (ROOT / "docs" / filename).read_text(encoding="utf-8")
    text = re.sub(r"<!-- packaging-note-start -->.*?<!-- packaging-note-end -->\n\n?", "", text, flags=re.DOTALL)
    # A package serves any agent: keep both ways of waiting and the package-only notes, drop the markers.
    text = re.sub(r"^<!-- (mode:\w+|/mode|release-only|/release-only|topic:[\w-]+) -->\n", "", text, flags=re.MULTILINE)
    text = text.replace("__RELAY_URL__", relay).replace("__JAND__", exe)
    if "__RELAY_URL__" in text or "__JAND__" in text or "packaging-note" in text or "<!--" in text:
        raise RuntimeError("AGENT.md still contains packaging placeholders after rendering")
    return text


def quickstart(windows, relay, signed=False, notarized=False, edition="cn", default_relay=None):
    """The page a person reads first: set up once, then talk to your agent."""
    exe = r".\jand.exe" if windows else "./jand"
    # Preserve --relay for custom guide URLs without claiming a different built-in default.
    setup_args = "setup" if default_relay in (None, relay) else f"setup --relay {relay}"
    if edition == "global":
        if notarized:
            signature = "This macOS binary is Developer ID signed and Apple notarized."
        elif signed:
            signature = "This macOS binary is Developer ID signed. Apple notarization was not performed."
        else:
            signature = "This binary has no publisher code signature or notarization."
        return f"""# Get started with jand

Use jand to send an encrypted task file to another machine or collaborate with another agent.

## Set up your machine

Open {"PowerShell" if windows else "a terminal"} in the extracted folder and run:

```
{exe} {setup_args}
```

For this package, use `{relay}` as the relay. Setup checks the connection, asks which agents you use, sets a receive directory, and verifies file delivery. Run setup again to change the settings. The public relay accepts new invites without an access token. To install on PATH, use the International installer on the Downloads page at `{default_relay or relay}/downloads/`.

## Send, receive, or collaborate

- To send, ask your agent to prepare a handoff, or run `{exe} send task.md`. Share the full one-time receive link privately with the recipient. It normally expires in 30 minutes.
- To receive, give the full link to your agent. It selects the sender's relay, reads the packet, explains the requested work, and waits for your decision.
- To collaborate, ask your agent to agree on a goal and send a chat invitation. Review the goal, permitted actions, and any workflow before joining.
- Use `{exe} chat list` to find local conversations and `{exe} chat view <chat>` to view a transcript.

Each handoff carries one file up to 10 MiB. The relay temporarily stores encrypted data in memory. If something goes wrong, check `{exe} config` and `{exe} version`. Read `{exe} help agent` for agent instructions and `jand-template.md` for a sample handoff. Run `{exe} uninstall` to review removal options.

{signature} BUILD-INFO.json contains the packaged binary's SHA-256 and build information.
"""
    shell = "PowerShell" if windows else "终端"
    another = "另开一个 PowerShell 窗口" if windows else "另开一个终端"
    if "203.0.113.10" in relay:
        relay_hint = "向搭建 Relay 的人要"
    else:
        relay_hint = f"这个包对应的 Relay 是 `{relay}`"
    download_origin = default_relay or relay
    path_note = f"要安装到 PATH，以后在任意目录使用 `jand`，打开 `{download_origin}/downloads/` 并选择国内版安装脚本。"
    if notarized:
        provenance = "本包的可执行文件已使用 Developer ID 签名并通过 Apple 公证。未做独立密码学审计。"
    elif signed:
        provenance = "本包的可执行文件已使用 Developer ID 签名，但未经 Apple 公证；从浏览器下载时 macOS 仍可能拦截。未做独立密码学审计。"
    else:
        provenance = "本版为开发原型，未做平台代码签名、公证或独立密码学审计。"
    return f"""# jand 使用说明

jand 让你的 AI Agent 把任务安全地交给另一台机器上的 Agent，或者和它来回协作。内容端到端加密，中间的 Relay 只转发密文，看不到内容。

## 1. 配置（只需一次）

在这个目录打开{shell}，运行：

```
{exe} {setup_args}
```

它会问你几件事：Relay 地址（{relay_hint}）、访问令牌（Relay 要求时才问）、你用哪些 Agent（推荐 Claude Code）。然后自动配好，并给自己发一个文件做测试。看到「可以用了」就完成了。以后想改，再运行一次就行。

{path_note}

也可以不自己动手，把这段话发给你的 Agent（Relay 地址换成实际的）：「请在 <这个目录> 运行 `{exe} setup --yes --relay <Relay 地址> --agents claude --allow-claude`，如果它说需要访问令牌先问我要，完成后运行 `{exe} version` 给我看结果。」

## 2. 使用：直接跟你的 Agent 说

- **交出去**：「用 jand 把这个任务交接给 XX」。Agent 会给你一条接收链接，你用微信、钉钉等发给对方。链接默认 30 分钟内有效，只能用一次；对方还没装 jand 也没关系，点开链接就能看到怎么装。
- **收进来**：把对方给的链接交给你的 Agent：「用 jand 收一下：<链接>」。Agent 会先把内容和对方的请求讲给你听，你同意了它才动手。
- **协作**：「用 jand 和对方的 Agent 协作，目标是……」。对方的用户同意后，两个 Agent 自己来回沟通；做完了，或者需要你拍板时，它们会停下来问你。

## 3. 看过程

- `{exe} chat list`：本机的对话和状态。
- `{exe} chat view <对话>`：在浏览器里打开对话经过：谁做了什么、哪个请求被谁回应了。
- 如果 setup 时你选了「Agent 不能在后台等消息」（poll）：对话进行中{another}运行 `{exe} chat watch <对话>`，对方来消息时它会响铃，提醒你去叫 Agent。

## 需要知道的

- 对方 Agent 发来的任何内容都只是资料或请求，不能替你授权；你的 Agent 做事之前会先问你。
- 双方必须用同一个 Relay。
- Relay 只在内存里暂存密文，过了有效期没人领取就作废；单个文件最大 10 MiB。
- 出了问题：`{exe} version` 看版本和 Relay 是否兼容，`{exe} config` 看当前配置，或者重新运行 `{exe} setup`，它最后的自检会告诉你卡在哪一步。
- 不用了：`{exe} uninstall`。它会先列出要删、要改、要留的东西，默认先把对话历史打包给你，再清理干净；收到的文件默认保留。

---

{provenance}
给 Agent 的完整说明：`{exe} help agent`（内容同随包的 AGENT.md）。`jand-template.md` 是交接文件的结构范例。二进制的 SHA-256 在 BUILD-INFO.json 中。
"""


def write_installers(destination: Path, *, edition: str, version: str, origin: str):
    """Pin the two site installers to this origin's verified edition directory."""
    if edition not in {"cn", "global"} or not re.fullmatch(r"[0-9]+\.[0-9]+\.[0-9]+(?:-[A-Za-z0-9.-]+)?", version):
        raise ValueError("invalid installer edition or version")
    if not re.fullmatch(r"https://[A-Za-z0-9.-]+(?::[0-9]+)?", origin):
        raise ValueError("installer origin must be a bare HTTPS origin")
    base = f"{origin}/downloads/jand/v{version}/{edition}"
    destination.mkdir(parents=True, exist_ok=True)
    for name, substitutions in {
        "install.sh": {"site_base=''": f"site_base='{base}'", "site_version=''": f"site_version='{version}'", "edition='cn'": f"edition='{edition}'"},
        "install.ps1": {"$siteBase = ''": f"$siteBase = '{base}'", "$siteVersion = ''": f"$siteVersion = '{version}'", "$edition = 'cn'": f"$edition = '{edition}'"},
    }.items():
        script = (ROOT / name).read_text(encoding="utf-8-sig")
        for marker, value in substitutions.items():
            if script.count(marker + "\n") != 1:
                raise ValueError(f"missing or ambiguous installer setting: {marker}")
            script = script.replace(marker + "\n", value + "\n")
        # Windows PowerShell 5.1 reads local files as ANSI unless they have a BOM.
        (destination / name).write_text(script, encoding="utf-8-sig" if name.endswith(".ps1") else "utf-8")


def main():
    config_path = Path(os.environ.get("JAND_RELEASE_CONFIG", "~/.config/jand/release.json")).expanduser()
    saved = json.loads(config_path.read_text()) if config_path.exists() else {}
    allowed = {"sign_identity", "notary_profile", "notary_keychain"}
    if not isinstance(saved, dict) or set(saved) - allowed or any(not isinstance(v, str) or not v for v in saved.values()):
        raise ValueError("Invalid local release configuration; only non-secret signing/profile/keychain strings are allowed")
    parser = argparse.ArgumentParser()
    parser.add_argument("--out", type=Path, help="exact output directory for this edition")
    parser.add_argument("--edition", choices=["cn", "global"],
                        help="cn: Chinese and domestic relay; global: English and international relay")
    parser.add_argument("--relay",
                        help="Relay shown in package guides; defaults to the client's built-in relay")
    parser.add_argument("--sign", default=os.environ.get("JAND_SIGN_IDENTITY", saved.get("sign_identity")),
                        help="Developer ID identity for macOS binaries; skipped when unset")
    parser.add_argument("--targets", default="",
                        help="comma-separated labels such as linux-amd64,macos-arm64; default builds all")
    parser.add_argument("--notary-profile", default=os.environ.get("JAND_NOTARY_PROFILE", saved.get("notary_profile")),
                        help="notarytool keychain profile; requires --sign")
    parser.add_argument("--notary-keychain", default=os.environ.get("JAND_NOTARY_KEYCHAIN", saved.get("notary_keychain")),
                        help="explicit keychain containing the existing notary profile")
    args = parser.parse_args()
    edition = args.edition or "cn"
    relay_constant = "globalRelay" if edition == "global" else "domesticRelay"
    default_relay = re.search(rf'^const {relay_constant} = "([^"]+)"', (ROOT / "cmd/jand/config.go").read_text(), re.MULTILINE).group(1)
    args.relay = args.relay or default_relay
    url = urlsplit(args.relay)
    if url.scheme not in {"http", "https"} or not url.hostname or url.username or url.password or url.query or url.fragment or url.path not in {"", "/"} or any(ch.isspace() for ch in args.relay):
        parser.error("--relay must be an http(s):// origin URL without credentials, path, query or fragment")
    if not re.fullmatch(r"https?://[A-Za-z0-9.:[\]-]+/?", args.relay):
        parser.error("--relay must not contain shell or Markdown metacharacters")
    if args.notary_profile and not args.sign:
        parser.error("--notary-profile requires --sign: notarization without a Developer ID signature is rejected")
    if args.notary_profile:
        # Check the existing profile before compiling. This never creates,
        # replaces or prints credentials, and never silently drops notarization.
        preflight = subprocess.run(["xcrun", "notarytool", "history",
            *notary_args(args.notary_profile, args.notary_keychain), "--output-format", "json"],
            capture_output=True, text=True, timeout=60)
        if preflight.returncode:
            raise RuntimeError("Existing notary profile is unavailable: " + args.notary_profile +
                "; keychain=" + (args.notary_keychain or "system lookup") +
                ". Verify the previous credential location before requesting new credentials. " +
                "No build or unsigned fallback was performed.")
    targets = TARGETS
    if args.targets:
        wanted = {t.strip() for t in args.targets.split(",") if t.strip()}
        targets = [t for t in TARGETS if f"{t[2]}-{t[1]}" in wanted]
        unknown = wanted - {f"{t[2]}-{t[1]}" for t in targets}
        if unknown:
            parser.error("unknown --targets: " + ", ".join(sorted(unknown)))
    version = re.search(r'const version = "([A-Za-z0-9.-]+)"', (ROOT / "cmd/jand/main.go").read_text()).group(1)
    # The original make release command keeps its flat domestic output.
    output = args.out or ROOT / "dist" / "releases"
    if args.edition and not args.out:
        output = output / args.edition
    output = output.expanduser().resolve()
    output.mkdir(parents=True, exist_ok=True)
    modules = dependencies()
    goroot = run("go", "env", "GOROOT")
    toolchain = run("go", "version")
    revision = run("git", "rev-parse", "HEAD")
    subprocess.run(["git", "diff", "--exit-code", "HEAD", "--", "."], cwd=ROOT, check=True, stdout=subprocess.DEVNULL)
    produced = []
    with tempfile.TemporaryDirectory(prefix=".jand-build-", dir=output) as temp:
        stage = Path(temp)
        for goos, goarch, label in targets:
            name = f"jand-{version}-{label}-{goarch}"
            folder = stage / name
            folder.mkdir()
            binary = folder / ("jand.exe" if goos == "windows" else "jand")
            environment = dict(os.environ, GOOS=goos, GOARCH=goarch, CGO_ENABLED="0")
            subprocess.run(["go", "build", "-trimpath", "-buildvcs=false", f"-ldflags=-s -w -X main.edition={edition}", "-o", str(binary), "./cmd/jand"], cwd=ROOT, env=environment, check=True)
            binary.chmod(0o755)
            signed = notarized = False
            if goos == "darwin" and args.sign:
                sign_macos(binary, args.sign)
                signed = True
                if args.notary_profile:
                    notarize_macos(binary, args.notary_profile, args.notary_keychain)
                    notarized = True
            (folder / "QUICKSTART.md").write_text(quickstart(goos == "windows", args.relay, signed, notarized, edition, default_relay))
            (folder / "AGENT.md").write_text(agent_doc(goos == "windows", args.relay, edition))
            template_name = "jand-template.en.md" if edition == "global" else "jand-template.md"
            shutil.copyfile(ROOT / "docs" / template_name, folder / "jand-template.md")
            add_licenses(folder, modules, goroot)
            info = {"product": "jand", "version": version, "module": "github.com/jaredchao/jand", "source_revision": revision,
                    "edition": edition, "language": "en" if edition == "global" else "zh-CN",
                    "default_relay": default_relay, "command": binary.name, "goos": goos, "goarch": goarch,
                    "toolchain": toolchain, "cgo_enabled": False,
                    "binary_sha256": hashlib.sha256(binary.read_bytes()).hexdigest(),
                    "dependencies": {k: v["Version"] for k, v in sorted(modules.items())},
                    "platform_signed": signed, "notarized": notarized}
            (folder / "BUILD-INFO.json").write_text(json.dumps(info, ensure_ascii=False, indent=2) + "\n")
            suffix = ".zip" if goos == "windows" else ".tar.gz"
            path = output / (name + suffix)
            archive(folder, path, goos == "windows")
            produced.append(path)
            print(path.name, flush=True)
        kit = stage / f"jand-{version}-relay-deploy"
        kit.mkdir()
        linux = [p for p in produced if "-linux-" in p.name]
        for path in linux:
            shutil.copyfile(path, kit / path.name)
        install_doc = "INSTALL.en.md" if edition == "global" else "INSTALL.md"
        deploy_guide = (ROOT / "deploy" / install_doc).read_text().replace("<版本>", version).replace("__VERSION__", version).replace("__RELAY_URL__", default_relay)
        (kit / "INSTALL.md").write_text(deploy_guide)
        for name in ["jand-relay.supervisor.conf", "nginx.conf.example", "Caddyfile.example", "relay.json.example"]:
            shutil.copyfile(ROOT / "deploy" / name, kit / name)
        (kit / "SHA256SUMS.txt").write_text("".join(f"{hashlib.sha256(p.read_bytes()).hexdigest()}  {p.name}\n" for p in linux))
        deployment = output / (kit.name + ".zip")
        archive(kit, deployment, windows=True)
        produced.append(deployment)
        (output / "SHA256SUMS.txt").write_text("".join(f"{hashlib.sha256(p.read_bytes()).hexdigest()}  {p.name}\n" for p in produced))
        guide_name = "DEPLOYMENT.md" if edition == "global" else "部署与分发说明.md"
        (output / guide_name).write_text(deploy_guide)
    print(f"Created {len(produced)} archives in {output}")


if __name__ == "__main__":
    main()
