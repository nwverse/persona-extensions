---
name: persona-alipan
description: 通过本机安装的 aliyunpan 命令行操作阿里云盘：扫码登录、列目录、建目录、递归上传文件夹、创建私密永久分享（带提取码）和查看分享列表。替代容易随网页改版失效的浏览器点击脚本。
---

# Persona 阿里云盘

登录走阿里云官方 passport 扫码协议（`passport.aliyundrive.com`，与网页端同一套端点），**不经过任何第三方中转**；文件操作调用用户本机安装的开源 CLI [`tickstep/aliyunpan`](https://github.com/tickstep/aliyunpan)（Apache-2.0），不打包二进制。官方令牌保存在数据目录 `official-token.json`（0600），CLI 配置在 `aliyunpan-config/`（0700/0600），日志只记元数据与输出哈希。

## 首次使用

1. 先调 `personaalipan_doctor`：
   - 登录态优先看官方 `official-token.json`；`binary_found=false` 只影响文件操作，登录本身不依赖 CLI。
   - 需要文件操作而 `binary_found=false` 时，把返回里的安装命令交给用户在本机执行（或经批准后安装），然后重新 doctor。
2. 调 `personaalipan_login_start`：返回 `qr_image_path`（本地 PNG 绝对路径）。**把二维码图片路径交回用户用阿里云盘 App 扫码并在手机上确认，只需一步**；二维码约 5 分钟有效。
3. 用户确认后（或拿到主管转回的“已扫码”消息后）调 `personaalipan_login_poll`：
   - `waiting_scan` / `scanned`：继续等待。
   - `success`：官方令牌已落盘，可用 `whoami` 核对昵称。
   - `expired` / `canceled` / `failed`：重新 `login_start`。

## 日常操作顺序

- 列目录：`personaalipan_ls(path="/")`；需要 file_id/原始字节用 `detail=true`。
- 建目录：`personaalipan_mkdir(path="/某目录")`（写操作，默认弹确认卡）。
- 上传：`personaalipan_upload(local_path="本地绝对路径", remote_dir="/目标目录")`。递归上传整个文件夹，**默认 `-skip` 跳过同名文件，绝不覆盖、不把旧文件移入回收站**。返回本地文件数/字节数与 CLI 上报字节数；两者应一致或接近。
- 建分享：`personaalipan_share_create(path="/某文件夹")`，得到 `url` 与 4 位 `code`。固定为**私密 + 永久**（`-mode 1 -time 0`）。可传 4 位 `password` 自定义提取码。
  - 平台限制：阿里云盘**不允许分享压缩包**，要分享请传文件夹；若返回“该文件类型不允许分享”，改为对包含内容的文件夹建分享。
  - 提取码只在该工具返回里出现，**不写审计日志**；需要交付给用户时按本地凭据方式保存，不要写进公开文案。
- 分享列表：`personaalipan_share_list`（走 CLI 隐藏的 `sharew list`，扩展自动设置 `ALIYUNPAN_NONE_OPENAPI=1`）。

## 安全边界

- 第一版**没有**删除、移动、重命名、覆盖类工具；不要尝试用其他通道绕过。
- 写操作默认需要 Persona 确认卡（`require_confirmation=true`）；机主可在设置关闭，关闭后仍全部审计。
- 审计可用 `personaalipan_audit` 查看；审计中没有 token、没有提取码。
- 路径参数只接受云端绝对路径（以 `/` 开头或根相对），禁止 `..`；本地路径必须是 hub 机器上的真实路径。

## 故障排查

- `未登录账号` / `WEB客户端未登录`：重新走 `login_start`。
- doctor 找不到二进制但确实装了：在扩展设置 `alipan_path` 填绝对路径。
- 上传中途失败：看返回 `failed_count` 与 `message`；修复后重跑同一命令即可，`-skip` 保证不重复覆盖。
- 分享列表为空但刚建过：确认分享建在“资源库”（私密分享只支持资源库；CLI 会提示切换 drive）。
