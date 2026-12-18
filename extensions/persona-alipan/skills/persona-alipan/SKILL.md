---
name: persona-alipan
description: 通过阿里云盘官方网页协议直连操作阿里云盘：扫码登录、列目录、建目录、递归分片上传文件夹（含秒传）、创建私密永久分享（带提取码）和查看分享列表。运行时不依赖 aliyunpan CLI，也不经第三方中转。
---

# Persona 阿里云盘（官方 Web 协议直连）

本扩展在进程内直接调用阿里云盘网页端使用的官方协议（`passport/auth/api.aliyundrive.com`），**不是开放平台 OAuth，也不经过 tickstep 等任何第三方中转，不需要在本机安装 aliyunpan**。令牌保存在扩展数据目录 `official-token.json`（0600），日志只记元数据与输出哈希。

## 首次使用

1. 调 `personaalipan_doctor`：`state=ready` 即已登录；`logged_in=false` 时进入登录。
2. 调 `personaalipan_login_start`：返回 `qr_image_path`（本地 PNG 绝对路径）。**把二维码图片路径交回用户，用阿里云盘 App 扫码并在手机上确认，只需一步**；二维码约 5 分钟有效，不要空转轮询。
3. 用户确认后调 `personaalipan_login_poll`：
   - `waiting_scan` / `scanned`：继续等待；
   - `success`：官方令牌已落盘（含 refresh token，扩展会自动向 `api.aliyundrive.com/token/refresh` 续期）；
   - `expired` / `canceled` / `failed`：重新 `login_start`。

## 日常操作

- 列目录：`personaalipan_ls(path="/")`；返回原生 `entries`（name/is_dir/size/modified/file_id）与计数。
- 建目录：`personaalipan_mkdir(path="/某目录")`（写操作，默认确认卡）。路径可多级，扩展逐级创建且对已存在目录幂等复用。
- 上传：`personaalipan_upload(local_path="本地绝对路径", remote_dir="/目标目录")`。递归上传整个文件夹，保留相对目录结构；8MiB 分片 + SHA-1 前缀秒传；返回本地文件数/字节、实际上传数/字节、秒传数和失败清单。**不覆盖、不删除、不移动**（服务端 auto_rename）。
- 建分享：`personaalipan_share_create(path="/某文件夹")`，固定**私密 + 永久**（expiration 为空），返回 `url` 与 4 位 `code`；可传 `password` 自定义。
  - 平台限制：压缩包不能分享，要分享文件夹；若返回类型不允许，改为对包含内容的文件夹建分享。
  - **已知服务端门控（2026-12 真机验证）**：部分账号（响应头带 `label=deskgray`）的网页协议 `/adrive/v2/share_link/create` 会被阿里网关统一拒绝为 `403 请升级至最新版本使用此功能`，与令牌范围、设备签名、Cookie、请求头无关；此时工具返回 `error=share_client_gate`。不要换头/换签名反复重试。
  - **正式解法＝开放平台通道**：让用户在 open.alipan.com 注册应用、完成实名/审核并开通 `file:share:write` 等 scope，把 AppId/AppSecret 配成 hub secret `alipan_app_id`/`alipan_app_secret`；然后调 `personaalipan_open_login_start` 出码、`personaalipan_open_login_poll` 完成授权。之后 `share_create` 自动走 `/adrive/v1.0/openFile/createShare`（正式接口，支持永久+提取码）。注册与审核只能用户本人完成，Agent 不能代办。
  - 提取码只在该工具返回里出现，**不写审计**；交付给用户时按本地凭据处理，不要写进公开文案。
- 分享列表：`personaalipan_share_list`（原生 `/adrive/v3/share_link/list`），提取码仅在本次返回中。

## 安全边界

- 第一版**没有**删除、移动、重命名、覆盖工具；不要尝试其他通道绕过。
- 写操作默认需要 Persona 确认卡（`require_confirmation=true`）；关闭后仍全部审计。
- 审计可用 `personaalipan_audit` 查看；审计中没有 token、没有提取码。
- 云端路径禁止 `..`、换行；本地路径必须是 hub 机器真实路径。

## 故障排查

- token 过期：扩展自动 refresh 一次；refresh 也失败（如 refresh_token 失效）时重新扫码。
- 上传部分失败：看返回 `failed` 清单，修复后重跑；已上传分片/秒传不会重复造成破坏。
- 若账号触发风控要求设备签名，再按官方 Web 设备 session（secp256k1）增强；当前 v2 端点无需签名。
