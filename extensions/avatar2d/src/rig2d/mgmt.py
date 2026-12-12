"""Management API of the avatar2d extension: the extension's own HTTP (runtime.http), served on the unix socket the
extension manager gives it and reached by the owner's apps, the assistant and tools through the hub at
/api/v1/extensions/avatar2d/<path>. The contract service (launch/poster) is separate: loopback TCP with its own key.

Who may call: the hub forwards only after its own authentication and tells the extension who is calling in
X-Persona-Role (it removes Authorization, cookies and every client X-Persona-* header first). No role header means the
extension manager's own call on the socket; role "full" is a full device. Anything else (answer-only devices, other
extensions) gets 403: packs are private pictures and the service key opens the avatar.

Routes (minimal; the design's staged imports, gate and skill come later):
  GET  /health                      {state, sessions, max_sessions, pack, version}
  GET  /status                      health + service url, quality self-test, library usage, recent calls
  GET  /packs[?versions=1]          the library
  GET  /packs/{id}                  one pack, with its import warnings
  POST /packs?name=&as=&activate=   raw zip body: import (ready pack or parts + rects JSON) -> 201 / 422
  PUT  /active                      {pack, version?, variant?, when?: next_call|now} — no restart
  DELETE /packs/{id}[/versions/{n}]
  GET  /service                     {url, key}: what the realtime voice extension's avatar_url / avatar_key take
  POST /sessions/current/expression controls v1 section 4 fields; starts now in the running call(s)
  GET  /calls?limit=                per-call numbers
"""
from __future__ import annotations

import asyncio
import json
import os
import re

from aiohttp import web

UPLOAD_MAX = 200 * 1024 * 1024
ID_RE = re.compile(r"^[A-Za-z0-9][A-Za-z0-9_.:-]{0,127}$")
# HTTP status of a refused upload, by its first problem's code (anything else: 422 invalid pack)
UPLOAD_STATUS = {"too_big": 413, "too_big_stream": 413, "bad_request": 400, "invalid_id": 400, "id_taken": 409,
                 "too_many_imports": 409}


def _err(status: int, code: str, message: str, **extra) -> web.Response:
    return web.json_response(dict({"error": code, "message": message}, **extra), status=status)


def _store_err(e) -> web.Response:
    """A StoreError (rig2d.store) as the API's error answer: its status, its first problem's code and plain message,
    and every problem."""
    first = e.problems[0] if e.problems else {"code": "store_error", "message": str(e)}
    return _err(e.status, first["code"], first["message"], problems=e.problems)


@web.middleware
async def _roles(request: web.Request, handler):
    role = request.headers.get("X-Persona-Role")
    if role is not None and role != "full":
        return _err(403, "forbidden", "只有完整设备可以管理数字人。")
    return await handler(request)


def build_app(w) -> web.Application:
    """w: the service's Worker (rig2d/service.py), which owns the store, the active pack and the sessions."""
    from .store import StoreError

    store = w.store
    loop_exec = None  # default executor: imports decode PNGs and must not block the event loop

    def need_store():
        if store is None:
            raise web.HTTPConflict(text=json.dumps({"error": "no_store", "message": "这个服务用的是单个角色包，没有角色库。"}),
                                   content_type="application/json")

    async def health(_r):
        rt = w.runtime
        return web.json_response({"state": "ready", "sessions": len(w.active_sessions),
                                  "max_sessions": w.args.max_sessions, "pack": rt.id,
                                  "version": rt.meta.get("version")})

    async def status(_r):
        rt = w.runtime
        out = {"state": "ready", "sessions": len(w.active_sessions), "max_sessions": w.args.max_sessions,
               "service": {"url": f"http://{_hostport(w)}/launch", "key_set": bool(w.key)},
               "active": {"pack": rt.id, "version": rt.meta.get("version"), "label": rt.pack.label,
                          "source": rt.meta.get("source"), "variant": w.active.get("variant") or None,
                          "size": [rt.w, rt.h], "canvas": list(rt.canvas)},
               "controls": rt.controls(w.variant), "quality": {k: v for k, v in w.quality.items() if k != "pack_dir"},
               "cpu": w.cpu(), "workers": len(w.procs)}
        if store is not None:
            out["library"] = store.usage()
        out["recent_calls"] = _calls(w, 5)
        return web.json_response(out)

    async def packs(r):
        need_store()
        return web.json_response({"packs": store.packs(versions=r.query.get("versions") in ("1", "true")),
                                  "pack_path": bool(w.args.pack_path)})

    async def pack(r):
        need_store()
        try:
            return web.json_response(store.pack(r.match_info["id"]))
        except StoreError as e:
            return _store_err(e)

    async def upload(r):
        need_store()
        name = r.query.get("name") or "upload.zip"
        as_ = r.query.get("as") or "new_version"
        if as_ not in ("new_version", "new_pack"):
            return _err(400, "bad_request", "as 只能是 new_version 或 new_pack。")
        if r.content_length is not None and r.content_length > UPLOAD_MAX:
            return _err(413, "too_big", f"这个压缩包有 {r.content_length // (1024 * 1024)} MB，超过 200 MB 上限。去掉用不到的图片，或把 PNG 压缩一下再传。")
        data = await r.read()
        if not data:
            return _err(400, "empty", "没有收到文件内容：请把 zip 文件作为请求体上传。")
        activate = r.query.get("activate") in ("1", "true")
        res = await asyncio.get_running_loop().run_in_executor(
            loop_exec, lambda: store.import_zip(data, name, as_=as_, pack=r.query.get("pack"), activate=activate))
        if not res.get("ok"):
            code = (res.get("errors") or [{}])[0].get("code", "invalid_pack")
            return web.json_response(dict(res, error="invalid_pack"), status=UPLOAD_STATUS.get(code, 422))
        if res.get("activated"):
            await asyncio.get_running_loop().run_in_executor(loop_exec, w.switch, "next_call")
        return web.json_response(res, status=201)

    async def put_active(r):
        need_store()
        if w.args.pack_path:
            return _err(409, "pack_path_set", "设置里填了本机角色包路径（pack_path），正在用它。要切换角色库里的角色，先把这个设置清空。")
        try:
            body = await r.json()
            pid = body["pack"]
            if not isinstance(pid, str) or not ID_RE.match(pid):
                raise ValueError("pack")
            version = body.get("version")
            if version is not None and (isinstance(version, bool) or not isinstance(version, int)):
                raise ValueError("version")
            variant = body.get("variant")
            if variant is not None and not isinstance(variant, str):
                raise ValueError("variant")
            when = body.get("when") or "next_call"
            if when not in ("next_call", "now"):
                raise ValueError("when")
        except Exception:  # noqa: BLE001
            return _err(400, "bad_request", "请求要像这样：{\"pack\": \"<id>\", \"version\": 2, \"variant\": \"base\", \"when\": \"next_call\"}。")
        try:
            store.set_active(pid, version, variant)
        except StoreError as e:
            return _store_err(e)
        res = await asyncio.get_running_loop().run_in_executor(loop_exec, w.switch, when)
        return web.json_response(res)

    async def delete_pack(r):
        need_store()
        pid = r.match_info["id"]
        v = r.match_info.get("v")
        try:
            res = store.delete(pid, int(v) if v is not None else None)
        except StoreError as e:
            return _store_err(e)
        if pid == w.runtime.id:  # it drew the deleted pack: the active one now (or the placeholder when none is left)
            await asyncio.get_running_loop().run_in_executor(loop_exec, w.switch, "next_call")
        return web.json_response(res)

    async def service(_r):
        return web.json_response({"url": f"http://{_hostport(w)}/launch", "key": w.key})

    async def expression(r):
        try:
            body = await r.json()
            name = body["name"]
            if not isinstance(name, str):
                raise ValueError("name")
        except Exception:  # noqa: BLE001
            return _err(400, "bad_request", "请求要像这样：{\"name\": \"smile\", \"intensity\": 0.6}。")
        if name != "neutral" and name not in w.runtime.expressions:
            return _err(400, "unknown_expression", f"这个角色不会做「{name}」。能做的：{'、'.join(w.runtime.expressions)}。")
        cmd = {"name": name, "intensity": _clamp(body.get("intensity", 0.6), 0.0, 1.0, 0.6),
               "duration_ms": _clamp(body.get("duration_ms"), 0, 10000, None, int),
               "direction": body.get("direction") if body.get("direction") in ("left", "right") else None,
               "offset_ms": _clamp(body.get("offset_ms", 0), 0, 30000, 0, int)}
        if cmd["duration_ms"] is not None and 0 < cmd["duration_ms"] < 300:
            cmd["duration_ms"] = 300
        n = w.expression_now(cmd)
        if not n:
            return _err(409, "no_call", "现在没有通话。表情只在通话中生效。")
        return web.json_response({"ok": True, "sessions": n})

    async def calls(r):
        try:
            limit = max(1, min(50, int(r.query.get("limit", "10"))))
        except ValueError:
            limit = 10
        return web.json_response({"calls": _calls(w, limit)})

    app = web.Application(middlewares=[_roles], client_max_size=UPLOAD_MAX + 1024 * 1024)
    app.router.add_get("/health", health)
    app.router.add_get("/status", status)
    app.router.add_get("/packs", packs)
    app.router.add_post("/packs", upload)
    app.router.add_get("/packs/{id}", pack)
    app.router.add_delete("/packs/{id}", delete_pack)
    app.router.add_delete("/packs/{id}/versions/{v:[0-9]+}", delete_pack)
    app.router.add_put("/active", put_active)
    app.router.add_get("/service", service)
    app.router.add_post("/sessions/current/expression", expression)
    app.router.add_get("/calls", calls)
    return app


def _clamp(v, lo, hi, default, cast=float):
    if v is None or isinstance(v, bool) or not isinstance(v, (int, float)):
        return default
    return cast(min(max(v, lo), hi))


def _hostport(w) -> str:
    host = w.args.host
    return f"[{host}]:{w.args.port}" if ":" in host else f"{host}:{w.args.port}"


def _calls(w, limit: int) -> list[dict]:
    path = getattr(w.host, "stats_path", None) or os.path.join(w.args.data_dir or w.args.logdir,
                                                              "stats" if w.args.data_dir else "", "calls.jsonl")
    try:
        with open(path) as f:
            lines = f.readlines()[-limit:]
    except OSError:
        return []
    out = []
    for line in reversed(lines):
        try:
            out.append(json.loads(line))
        except ValueError:
            continue
    return out


async def start_mgmt(w, sock_path: str) -> web.AppRunner:
    """Serves the management API on the extension's unix socket (mode 0600, a stale socket removed first)."""
    try:
        os.unlink(sock_path)
    except FileNotFoundError:
        pass
    runner = web.AppRunner(build_app(w), access_log=None)
    await runner.setup()
    site = web.UnixSite(runner, sock_path)
    await site.start()
    os.chmod(sock_path, 0o600)
    return runner
