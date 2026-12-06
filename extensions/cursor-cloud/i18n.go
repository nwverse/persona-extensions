package main

import "strings"

type texts struct {
	title, running, attention, finished, other, noAgents, missingKey, more, refresh, back          string
	stop, stopConfirm, delete, deleteConfirm, openPR, openCursor, summary, conversation, noMessage string
	you, agent, status, repository, branch, created, finishedStat, runningStat, attentionStat      string
	cardRecent, conversationError, stopped, deleted, unnamed, latest                               string
	setupTitle, setupDetail, setupSteps, openDashboard, openDocs                                   string
	setupStep                                                                                      []string
}

var locales = map[string]*texts{
	"en": {
		title: "Cursor cloud agents", running: "Running", attention: "Needs attention", finished: "Finished", other: "Other",
		noAgents: "No cloud agents yet. Ask the assistant to launch one on a repository.", missingKey: "Add your Cursor API key in Settings › Extensions › Cursor Cloud Agents first.",
		more: "Load more", refresh: "Refresh", back: "Back", stop: "Stop", stopConfirm: "Stop this cloud agent? A follow-up resumes it.",
		delete: "Delete", deleteConfirm: "Permanently delete this cloud agent and its conversation?", openPR: "Open pull request", openCursor: "Open in Cursor",
		summary: "Summary", conversation: "Latest conversation", noMessage: "No messages yet.", you: "You", agent: "Agent",
		status: "Status", repository: "Repository", branch: "Branch", created: "Created",
		finishedStat: "Finished", runningStat: "Running", attentionStat: "Error / expired", cardRecent: "Latest",
		conversationError: "The conversation could not be read.", stopped: "Stopped the agent.", deleted: "Deleted the agent.", unnamed: "Untitled agent",
		latest:     "Of the latest %d agents",
		setupTitle: "Connect your Cursor account", setupDetail: "Cursor Cloud Agents needs a Cursor API key. It is saved encrypted on the hub and sent only to https://api.cursor.com.",
		setupSteps: "Set up in four steps", openDashboard: "Open the Cursor dashboard", openDocs: "Read the Cloud Agents API docs",
		setupStep: []string{
			"1. In the Cursor dashboard, create an API key under Integrations › User API Keys (or Service Accounts). It is shown only once: copy it right away.",
			"2. In the same dashboard, connect GitHub and grant access to the repositories or organizations the agents should work on.",
			"3. Paste the key into Settings › Extensions › Cursor Cloud Agents › Connection › Cursor API Key and save. Saving first checks it with GET /v0/me. Never paste the key into chat.",
			"4. Optional: set the default model, base branch, auto pull request or a proxy (under Advanced) in the same settings.",
		},
	},
	"zh-Hans": {
		title: "Cursor 云端代理", running: "进行中", attention: "需要处理", finished: "已完成", other: "其他",
		noAgents: "还没有云端代理。可以让助手在某个仓库上发起一个。", missingKey: "先在「设置 › 扩展 › Cursor Cloud Agents」里填写 Cursor API Key。",
		more: "加载更多", refresh: "刷新", back: "返回", stop: "停止", stopConfirm: "停止这个云端代理？之后追加指令会让它继续。",
		delete: "删除", deleteConfirm: "永久删除这个云端代理和它的对话？", openPR: "打开 Pull Request", openCursor: "在 Cursor 中打开",
		summary: "摘要", conversation: "最近的对话", noMessage: "还没有消息。", you: "你", agent: "代理",
		status: "状态", repository: "仓库", branch: "分支", created: "创建于",
		finishedStat: "已完成", runningStat: "进行中", attentionStat: "出错 / 过期", cardRecent: "最近",
		conversationError: "读不到对话。", stopped: "已停止。", deleted: "已删除。", unnamed: "未命名代理",
		latest:     "最近 %d 个代理",
		setupTitle: "连接你的 Cursor 账号", setupDetail: "Cursor 云端代理需要一把 Cursor API Key。Key 加密保存在 hub，只发往 https://api.cursor.com。",
		setupSteps: "四步完成配置", openDashboard: "打开 Cursor 控制台", openDocs: "查看 Cloud Agents API 文档",
		setupStep: []string{
			"1. 在 Cursor 控制台的 Integrations › User API Keys（或 Service Accounts）创建 API Key。Key 只显示一次，请立即复制。",
			"2. 在同一控制台连接 GitHub，并授权代理要操作的仓库或组织。",
			"3. 到「设置 › 扩展 › Cursor Cloud Agents」的「连接 › Cursor API Key」粘贴并保存。保存前会自动调用 GET /v0/me 验证。不要把 Key 发在聊天里。",
			"4. 可选：在同一设置里调整默认模型、基准分支、自动开 PR，或在「高级」里填代理。",
		},
	},
}

func textsFor(locale string) *texts {
	if t := locales[locale]; t != nil {
		return t
	}
	if strings.HasPrefix(locale, "zh") {
		return locales["zh-Hans"]
	}
	return locales["en"]
}
