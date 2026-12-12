"""The extension's settings (persona-extension.json "configuration"): defaults, validation and the stdlib pre-check of
a local pack directory. Every message is plain Chinese for the owner: what is wrong and how to fix it.
"""
import json
import os
import re
import stat

DEFAULT_LISTEN = "127.0.0.1:18790"
DEFAULT_MAX_SESSIONS = 4
MAX_SESSIONS_MOST = 8
QUALITIES = ("auto", "512", "720")
# What the engine's store accepts for one pack (docs/EXTENSION.md of the engine; design section 6.2).
PACK_BYTES_MOST = 300 * 1024 * 1024
PACK_FILES_MOST = 2000
PACK_JSON_MOST = 1024 * 1024

# Any port digits here, so a loopback address with a port out of range gets the port sentence, not the loopback one.
_LISTEN = re.compile(r"(127\.0\.0\.1|localhost):([0-9]{1,5})")


class ConfigError(ValueError):
    """A setting the extension cannot run with; str() is the owner-facing sentence."""


class Settings:
    """The settings as the program uses them: listen is normalized to 127.0.0.1:<port>."""

    def __init__(self, pack_path="", listen=DEFAULT_LISTEN, max_sessions=DEFAULT_MAX_SESSIONS, quality="auto"):
        self.pack_path = pack_path
        self.listen = listen
        self.max_sessions = max_sessions
        self.quality = quality

    def as_dict(self):
        return {"pack_path": self.pack_path, "listen": self.listen, "max_sessions": self.max_sessions,
                "quality": self.quality}

    def __eq__(self, other):
        return isinstance(other, Settings) and self.as_dict() == other.as_dict()

    def __repr__(self):
        return "Settings(%r)" % self.as_dict()


def parse_listen(value):
    """'127.0.0.1:<port>' for a loopback host:port (localhost becomes 127.0.0.1), or ConfigError.

    Only loopback: the contract service hands out the owner's private poster and runs calls on the hub's CPU, so it is
    never reachable from the network; its bearer key guards it against other programs on this machine."""
    if value is None or value == "":
        return DEFAULT_LISTEN
    if not isinstance(value, str):
        raise ConfigError("「服务地址」要写成 127.0.0.1:端口，比如 127.0.0.1:18790。")
    m = _LISTEN.fullmatch(value.strip())
    if not m:
        raise ConfigError("「服务地址」只能是本机环回地址加端口，比如 127.0.0.1:18790："
                          "数字人服务只给本机的实时语音用，不对网络开放。")
    port = int(m.group(2))
    if not 1024 <= port <= 65535:
        raise ConfigError("「服务地址」的端口要在 1024 到 65535 之间，比如 18790。")
    return "127.0.0.1:%d" % port


def parse(config):
    """Settings from the hub's configuration (defaults filled in), or ConfigError naming the first bad field."""
    config = config if isinstance(config, dict) else {}
    pack_path = config.get("pack_path") or ""
    if not isinstance(pack_path, str):
        raise ConfigError("「本机角色包目录」要填一个路径，或者留空。")
    pack_path = pack_path.strip()
    if pack_path and not os.path.isabs(pack_path):
        raise ConfigError("「本机角色包目录」要写完整路径（以 / 开头），是 hub 这台机器上的目录。")
    listen = parse_listen(config.get("listen"))
    n = config.get("max_sessions", DEFAULT_MAX_SESSIONS)
    if n is None:
        n = DEFAULT_MAX_SESSIONS
    if isinstance(n, bool) or not isinstance(n, (int, float)) or n != int(n) or not 1 <= n <= MAX_SESSIONS_MOST:
        raise ConfigError("「同时通话数」要在 1 到 %d 之间。" % MAX_SESSIONS_MOST)
    quality = config.get("quality") or "auto"
    if quality not in QUALITIES:
        raise ConfigError("「画面」只能选自动、512 或 720。")
    return Settings(pack_path, listen, int(n), quality)


def precheck_pack_dir(path):
    """Problems with a local pack directory that the standard library can see, as owner-facing sentences ([] when it
    looks like a pack). The engine's own check (rig2d) then validates every image; this one runs even before the
    engine's dependencies are installed, and reads nothing but pack.json and the directory listing."""
    try:
        st = os.stat(path)
    except FileNotFoundError:
        return ["找不到这个目录：hub 这台机器上没有它。要填 hub 本机上的路径，不是手机或别的电脑上的。"]
    except PermissionError:
        return ["hub 读不了这个目录（权限不够）。"]
    except OSError:
        return ["这个目录读不了。"]
    if not stat.S_ISDIR(st.st_mode):
        return ["这不是一个目录。要填角色包所在的目录（里面有 pack.json），不是某个文件。"]
    manifest = os.path.join(path, "pack.json")
    try:
        mst = os.lstat(manifest)
    except FileNotFoundError:
        return ["这个目录里没有 pack.json，不是角色包。零件图要先导入成角色包：在角色库里上传 zip，"
                "或用 rig2d 的导入命令生成。"]
    except OSError:
        return ["hub 读不了这个目录里的 pack.json（权限不够）。"]
    if not stat.S_ISREG(mst.st_mode):
        return ["pack.json 要是一个普通文件（不能是链接或目录）。"]
    if mst.st_size > PACK_JSON_MOST:
        return ["pack.json 太大了（超过 1 MB），不像是角色包的描述文件。"]
    try:
        with open(manifest, "rb") as f:
            doc = json.loads(f.read().decode("utf-8"))
    except UnicodeDecodeError:
        return ["pack.json 不是 UTF-8 文本。"]
    except ValueError as e:
        line = getattr(e, "lineno", None)
        return ["pack.json 不是有效的 JSON%s。" % ("（第 %d 行）" % line if line else "")]
    except OSError:
        return ["hub 读不了这个目录里的 pack.json（权限不够）。"]
    if not isinstance(doc, dict) or doc.get("format") != "rig2d-pack":
        return ["pack.json 不是 rig2d 角色包：里面要有 \"format\": \"rig2d-pack\"。"]
    if doc.get("version") != 1:
        return ["这个角色包的格式版本是 %s，这个扩展只认 1。" % json.dumps(doc.get("version"))]
    files, size = 0, 0
    for dirpath, dirnames, filenames in os.walk(path):
        files += len(filenames)
        for name in filenames:
            try:
                size += os.lstat(os.path.join(dirpath, name)).st_size
            except OSError:
                pass
        if files > PACK_FILES_MOST or size > PACK_BYTES_MOST:
            return ["这个目录太大：超过 300 MB 或 2000 个文件。角色包目录里只放 pack.json 和它用到的图片。"]
    return []
