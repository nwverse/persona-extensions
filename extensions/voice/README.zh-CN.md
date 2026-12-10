# 实时语音

[English](README.md) · [扩展开发](../../docs/development.md) · [安装](../../docs/installation.md)

在 App 里和 Persona 实时语音对话，并在 hub 上做会议转写，语音来自**你自己的 GPT-Live 兼容实时服务**。这是 hub 原内置 `voice` 扩展（`personad voice`，hub 的 `server/internal/modules/voice`）的官方扩展包：ID、贡献点、密钥和设置都与内置相同，程序用官方 Go SDK 构建。需要 hub 构建号 `202611281613` 或更新（`engines.persona`）：这样的 hub 会把已用表单配置的内置 `voice` 原地交给本包，并给本包它所依赖的具名 hub 权限和 `agent.changed` 事件（nwverse/persona#17859、#17856、#17894）。

| 扩展点 | 贡献 | 行为 |
| --- | --- | --- |
| `voice` | `voice` | App 的通话：`GET /ws`（通话协议 1 和 2）、`GET /info`（能力：target、runs、asks、resume、suspend、speak、meeting、dictation 等）、`GET /models`、`GET /voices`、`POST /speak`。 |
| `transcription` | `gpt-live` | hub 上的会议转写任务（`GET /transcription/gpt-live/ws`、`…/info`），实时与回放。 |
| `events` | `runs` | 订阅 `agent.changed`：不带内容的「这个对话变了 / 这一轮结束了」，让通话里的任务立刻知道。 |

三端 App 按类型找运行中的 `voice` 扩展，不需要改客户端。

## 设置

1. 准备一个 GPT-Live 兼容的实时服务地址（`wss://<主机>/v1/live`；`codex` 和 OpenAI `realtime` 协议也可以）和它的 API Key。
2. 安装扩展，填「服务地址」，把 Key 粘到「API Key」。Key 是必填密钥：没存之前 hub 显示「需要设置」，不启动扩展。
3. 可选：填流式 TTS 地址（`tts_url`，OpenAI 兼容的 `…/v1/audio/speech`）和它自己的 Key（`tts_key`）。
   请求带 `"stream": true`（服务拒绝时这通电话里就不再带），采样率也会从音频 `Content-Type`（`audio/L16; rate=22050`）里读。合成比实时慢、一次只处理一个请求的声音也能连着播：扩展最多提前排一段，没出声的段会重发一次；一段回复会先攒着，按测出来的速度算到后面来得及（最多 20 秒）再开始放，所以这种声音开口会晚一点。每段回复记一行只有数字的日志（`tts pieces (turn N): …`）。

每个 Key 都绑定在它的地址上：`url`（或 `tts_url`）换了主机，对应的 Key 会被清掉；地址为空时不能存 Key。hub 对官方包和内置一样保证这一点。

## 权限

不要 hub 完整令牌（`hub_api`）。只要下面 5 个具名权限：

| 权限 | 用途 |
| --- | --- |
| `kb.read` | `search_knowledge`（`GET /api/v1/kb-search`） |
| `agents.read` | 绑定的对话、它的记录、卡片和分诊开关；`agent.changed` 事件 |
| `agents.control` | 发出交代的任务、回答卡片、停止 |
| `machines.read` | 电脑的名字和是否在线 |
| `assistant.ask` | 主对话（在哪台电脑、新开一个） |

出网：只到你在 `url` 和 `tts_url` 里写的地址（`config:url:http`、`config:tts_url:http`：自己网络里的服务可以用 `ws://` 和 `http://`）。

## 与内置的差异

本包用扩展的令牌运行，看到的和任何扩展一样：

1. 专题（如健康空间）里的对话不能通话；私密卡不播报，也不能用语音代答。
2. 通话发给主对话的话，不再算作你本人的输入来参与「漏回复找回」。
3. 别处来的一轮，只有内置的飞书机器人会说出名字，其余都说「别的渠道」（hub 的渠道列表不对扩展开放）。
4. **1.0.0 不写通话存档。**`archive_machine`、`archive_dir` 两个设置保留在表单里（标注「需要 1.1.0」），升级和回滚都不丢；内置设了存档电脑的 hub 看不到升级入口，继续用内置。存档在 1.1.0 通过 hub 的「只新建」文件投递补上。
5. 只认设置表单：hub.json 里的上游、`ssh`、`key_file`、`key_command`、`fake` 协议和配额网关上游都留在内置（有这些的 hub 看不到升级入口）。
6. 会议通话按会话行判断房间（`origin` 为 `meeting`、`origin_ref` 为录音）；会议已结束的房间（`409 meeting_ended`）按「不是会议房间」结束通话。
7. 变化通过 `agent.changed` 送到通话，内置的 5 秒轮询保留作兜底；别的 manager 的电脑上的对话只靠轮询。
8. 主人的语言取 hub 启动时给的（`initialize` 的 locale）；设置表单是中文，TTS 字段另有英文和日文，与内置相同。
9. 没有 Key 时本包显示「需要设置」且不启动；内置是照常运行，在 `/info` 里说明。

## 移植保真

程序就是内置的代码。`tools/portcheck/check.sh` 对照 `port.json` 里记录的 persona 版本检查：57 个文件与 hub 的完全相同（只改 import 路径）；hub 私有包的最小副本（`internal/{channel,transcript,compat,nodeproto,prompts,i18n,lazyre}`）逐个声明与 hub 的逐字节相同；`internal/hubapi` 是 hub 的 `proto` 类型裁到只剩读到的字段（检查它恰好如此）；模板和词条逐字节复制；其余每个文件都在表里写明改了什么、为什么。`tools/portcheck/extract.sh` 重新生成副本；`tools/portcheck/hub-fixtures.sh` 重新生成 `testdata/hub`（hub 自己编码出的这些类型），由 `TestHubTypesDecodeHubFixtures` 解码检查。

## 开发

```sh
go -C extensions/voice test -race ./...
extensions/voice/tools/portcheck/check.sh   # 按 port.json 的版本取 persona，也可以传一个本地副本
scripts/package.sh voice
```
