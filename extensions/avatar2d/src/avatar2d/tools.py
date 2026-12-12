"""The read-only assistant tools (contributes.mcp_tools): mcp_tools.call answers from the engine's management API.

Both are access "read": they return names, numbers and plain sentences as JSON text, never a picture and never a key
(design section 7: the character's art does not go to the model). Errors the model sees are English, as the hub
expects of tool errors; the plain Chinese messages of the engine pass through as data.
"""
import json
import re

from .client import EngineError
from .wire import RpcError

STATUS, PACKS = "avatar2d_status", "avatar2d_packs"
TOOLS = (STATUS, PACKS)
TEXT_MOST = 16000
_SECRET = re.compile(r"(^|_)(key|token|secret|password|authorization)$", re.I)


def redact(value):
    """value without any field named like a credential (key, token, secret, …), at any depth. "key_set" stays."""
    if isinstance(value, dict):
        return {k: redact(v) for k, v in value.items() if not _SECRET.search(str(k))}
    if isinstance(value, list):
        return [redact(v) for v in value]
    return value


def _text(doc):
    text = json.dumps(redact(doc), ensure_ascii=False, indent=1, sort_keys=True)
    if len(text) > TEXT_MOST:
        text = text[:TEXT_MOST] + "\n…(truncated)"
    return text


def _args(params):
    args = params.get("args")
    if args is None:
        return {}
    if not isinstance(args, dict):
        raise RpcError("arguments must be a JSON object", "invalid_args")
    return args


def call(ext, params):
    name = params.get("contribution")
    if name not in TOOLS:
        raise RpcError("no tool %s" % name, "no_contribution")
    args = _args(params)
    if name == STATUS:
        if args:
            raise RpcError("avatar2d_status takes no arguments", "invalid_args")
        out = {"extension": ext.status()}
        if ext.ready():
            try:
                out["engine"] = ext.engine.status()
            except EngineError as e:
                out["engine_error"] = e.message
        return {"text": _text(out)}
    unknown = sorted(set(args) - {"versions"})
    if unknown:
        raise RpcError("unknown argument %s" % unknown[0], "invalid_args")
    versions = args.get("versions", False)
    if not isinstance(versions, bool):
        raise RpcError("versions must be true or false", "invalid_args")
    if not ext.ready():
        st = ext.status()
        raise RpcError("the avatar engine is not ready yet (state %s); call avatar2d_status for the reason"
                       % st.get("state"), "not_ready")
    try:
        lib = ext.engine.library(versions=versions)
    except EngineError as e:
        raise RpcError("the avatar engine did not list its packs (%s)" % e.code, "engine_error") from e
    # pack_path_in_use: the pack_path setting is in force, so calls use that local directory whatever is active.
    return {"text": _text({"packs": lib["packs"], "count": len(lib["packs"]), "pack_path_in_use": lib["pack_path"]})}
