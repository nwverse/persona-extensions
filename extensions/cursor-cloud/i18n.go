package main

import "strings"

type texts struct {
	title, running, attention, finished, other, noAgents, missingKey, more, refresh, back          string
	stop, stopConfirm, delete, deleteConfirm, openPR, openCursor, summary, conversation, noMessage string
	you, agent, status, repository, branch, created, finishedStat, runningStat, attentionStat      string
	cardRecent, conversationError, stopped, deleted, unnamed, latest                               string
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
		latest: "Of the latest %d agents",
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
		latest: "最近 %d 个代理",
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
