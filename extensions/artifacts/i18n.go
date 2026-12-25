package main

import (
	"fmt"
	"strings"
	"time"
)

// texts holds every user-facing string in en, zh-Hans, and ja.
type texts struct {
	title             string
	allConversations  string
	thisConversation  string
	sessionFilter     string
	searchPlaceholder string
	refresh           string
	back              string

	tabAll   string
	tabDoc   string
	tabSheet string
	tabImage string
	tabWeb   string
	tabOther string

	kindPDF     string
	kindDoc     string
	kindSheet   string
	kindSlide   string
	kindImage   string
	kindWeb     string
	kindMedia   string
	kindArchive string

	sectionPinned  string
	sectionRecent  string
	sectionEarlier string
	sectionHidden  string

	fromSource  string // %s -> task or agent title
	updatedTag  string
	missingTag  string
	pinnedBadge string
	onComputer  string // %s -> computer display name

	actionPin         string
	actionUnpin       string
	actionCopyPath    string
	actionOpenSession string
	actionOpenTask    string
	actionRemove      string
	actionRemoveAsk   string
	actionRestoreAll  string

	toastPinned     string
	toastUnpinned   string
	toastRemoved    string
	toastRestored   string
	toastCopied     string
	toastRefreshed  string
	toastNotFound   string
	toastSaveFailed string

	emptyTitle        string
	emptyDetail       string
	emptyHereTitle    string
	reading           string
	notWhole          string
	pictureGroup      string // %s -> source, %d -> count
	pictureCount      string // %d -> count
	emptyHereDetail   string
	emptyFilterTitle  string
	emptyFilterDetail string
	errorTitle        string
	errorDetail       string

	hiddenSummary     string // %d -> count
	listCut           string // %d -> count
	previewMetaTitle  string
	previewSource     string
	previewSelf       string
	previewComputer   string
	previewThisHost   string
	previewLocation   string
	previewUpdated    string
	previewSize       string
	previewTruncated  string
	previewRemoteNote string // %s -> computer display name
	previewFormatNote string // %s -> kind label
	previewBlocked    string
	previewMissing    string
	previewNoAccess   string
	previewEmpty      string

	justNow    string
	minsAgo    string // %d
	hoursAgo   string // %d
	daysAgo    string // %d
	monthLabel func(t time.Time) string
}

var zhHansTexts = &texts{
	title:             "产物",
	allConversations:  "全部会话",
	thisConversation:  "当前会话",
	sessionFilter:     "会话",
	searchPlaceholder: "搜索成品名称或来源",
	refresh:           "刷新",
	back:              "返回列表",

	tabAll:   "全部",
	tabDoc:   "文档",
	tabSheet: "表格",
	tabImage: "图片",
	tabWeb:   "网页",
	tabOther: "其他",

	kindPDF:     "PDF",
	kindDoc:     "文档",
	kindSheet:   "表格",
	kindSlide:   "演示",
	kindImage:   "图片",
	kindWeb:     "网页",
	kindMedia:   "媒体",
	kindArchive: "压缩包",

	sectionPinned:  "置顶",
	sectionRecent:  "最近",
	sectionEarlier: "更早",
	sectionHidden:  "已移出列表",

	fromSource:  "来自：%s",
	updatedTag:  "已更新",
	missingTag:  "原文件已移除",
	pinnedBadge: "已置顶",
	onComputer:  "位于 %s",

	actionPin:         "置顶",
	actionUnpin:       "取消置顶",
	actionCopyPath:    "复制路径",
	actionOpenSession: "打开原会话",
	actionOpenTask:    "打开关联任务",
	actionRemove:      "从列表移出",
	actionRemoveAsk:   "仅从「产物」列表隐藏，不会删除原文件。",
	actionRestoreAll:  "恢复全部",

	toastPinned:     "已置顶",
	toastUnpinned:   "已取消置顶",
	toastRemoved:    "已从列表移出（不会删除原文件）",
	toastRestored:   "已恢复移出的成品",
	toastCopied:     "已复制路径",
	toastRefreshed:  "已刷新",
	toastNotFound:   "找不到这个成品",
	toastSaveFailed: "未能保存，请稍后再试",

	emptyTitle:        "还没有成品",
	emptyDetail:       "对话或派出任务生成文档、表格、图片、报告等成品后，会自动出现在这里。",
	emptyHereTitle:    "这个会话还没有成品",
	reading:           "正在查找这里的成品…",
	notWhole:          "更早的 Agent 还没有全部读完，这里可能有遗漏。",
	pictureGroup:      "%s · %d 张图片",
	pictureCount:      "%d 张",
	emptyHereDetail:   "这个会话做出的文档、表格、图片等文件会出现在这里。要看别的会话，可以在上方切到「全部会话」。",
	emptyFilterTitle:  "没有符合条件的成品",
	emptyFilterDetail: "换个关键词或切换类型试试。",
	errorTitle:        "暂时无法读取产物",
	errorDetail:       "请确认扩展已获得只读权限，然后点刷新重试。",

	hiddenSummary:     "已从列表移出 %d 项（原文件未受影响）",
	listCut:           "这里显示最近 %d 个。更早的可以搜索，或按类型筛选。",
	previewMetaTitle:  "文件信息",
	previewSource:     "来源",
	previewSelf:       "Persona 对话",
	previewComputer:   "所在电脑",
	previewThisHost:   "当前电脑",
	previewLocation:   "在原电脑上的位置",
	previewUpdated:    "更新时间",
	previewSize:       "文件大小",
	previewTruncated:  "文件内容较长，这里展示前面部分。",
	previewRemoteNote: "这个文件在「%s」上，当前版本无法跨电脑直接预览内容。你可以复制路径到原电脑打开，或返回原会话查看。",
	previewFormatNote: "当前版本暂不支持在右侧直接预览%s内容。你可以复制路径在电脑上打开。",
	previewBlocked:    "为保护隐私与安全，该位置的文件不允许在扩展内直接读取内容。",
	previewMissing:    "当前电脑上找不到这个文件，可能已被移动或重命名。",
	previewNoAccess:   "插件还没有读取本机文件的权限，所以不能预览。这不代表文件丢了。要打开预览，请在运行 Persona 的电脑上执行下面的命令，或在管理界面的「扩展 › 产物 › 网络与隔离」里关闭「在沙箱中运行」。",
	previewEmpty:      "这个文件是空的。",

	justNow:  "刚刚",
	minsAgo:  "%d 分钟前",
	hoursAgo: "%d 小时前",
	daysAgo:  "%d 天前",
	monthLabel: func(t time.Time) string {
		return fmt.Sprintf("%d 年 %d 月", t.Year(), int(t.Month()))
	},
}

var enTexts = &texts{
	title:             "Artifacts",
	allConversations:  "All conversations",
	thisConversation:  "This conversation",
	sessionFilter:     "Conversation",
	searchPlaceholder: "Search deliverables or source",
	refresh:           "Refresh",
	back:              "Back to list",

	tabAll:   "All",
	tabDoc:   "Docs",
	tabSheet: "Tables",
	tabImage: "Images",
	tabWeb:   "Web",
	tabOther: "Other",

	kindPDF:     "PDF",
	kindDoc:     "Document",
	kindSheet:   "Spreadsheet",
	kindSlide:   "Slides",
	kindImage:   "Image",
	kindWeb:     "Web page",
	kindMedia:   "Media",
	kindArchive: "Archive",

	sectionPinned:  "Pinned",
	sectionRecent:  "Recent",
	sectionEarlier: "Earlier",
	sectionHidden:  "Removed from list",

	fromSource:  "From: %s",
	updatedTag:  "Updated",
	missingTag:  "File removed",
	pinnedBadge: "Pinned",
	onComputer:  "On %s",

	actionPin:         "Pin",
	actionUnpin:       "Unpin",
	actionCopyPath:    "Copy path",
	actionOpenSession: "Open source session",
	actionOpenTask:    "Open linked task",
	actionRemove:      "Remove from list",
	actionRemoveAsk:   "Hide from the Artifacts list only. The original file will not be deleted.",
	actionRestoreAll:  "Restore all",

	toastPinned:     "Pinned",
	toastUnpinned:   "Unpinned",
	toastRemoved:    "Removed from list (original file untouched)",
	toastRestored:   "Restored removed items",
	toastCopied:     "Path copied",
	toastRefreshed:  "Refreshed",
	toastNotFound:   "Artifact not found",
	toastSaveFailed: "Could not save changes",

	emptyTitle:        "No artifacts yet",
	emptyDetail:       "Documents, spreadsheets, images, and reports created in your conversations or tasks will show up here.",
	emptyHereTitle:    "Nothing made here yet",
	reading:           "Looking for files…",
	notWhole:          "Older Agents have not all been read yet, so some files may be missing here.",
	pictureGroup:      "%s · %d images",
	pictureCount:      "%d images",
	emptyHereDetail:   "Documents, spreadsheets, images and other files made in this conversation show up here. To see other conversations, choose All conversations above.",
	emptyFilterTitle:  "No matching artifacts",
	emptyFilterDetail: "Try a different keyword or category.",
	errorTitle:        "Could not load artifacts",
	errorDetail:       "Check that the extension has read-only permissions, then tap Refresh.",

	hiddenSummary:     "%d items removed from list (original files untouched)",
	listCut:           "Showing the latest %d. Search or filter by type to find older ones.",
	previewMetaTitle:  "File details",
	previewSource:     "Source",
	previewSelf:       "Persona conversation",
	previewComputer:   "Computer",
	previewThisHost:   "This computer",
	previewLocation:   "Location on original computer",
	previewUpdated:    "Updated",
	previewSize:       "Size",
	previewTruncated:  "Showing the beginning of a long file.",
	previewRemoteNote: "This file lives on \"%s\" and cannot be previewed directly across computers yet. Copy its path to open it there, or jump back to the source session.",
	previewFormatNote: "Inline preview is not available for %s files yet. Copy the path to open it on your computer.",
	previewBlocked:    "To protect privacy and security, files in this location cannot be read inside the extension.",
	previewMissing:    "This file is no longer at its original location on this computer.",
	previewNoAccess:   "Artifacts does not have permission to read files on this computer yet, so it cannot show a preview. This does not mean the file is lost. To turn previews on, run the command below on the computer running Persona, or open Extensions › Artifacts › Network and isolation on the admin page and turn off Run in a sandbox.",
	previewEmpty:      "This file is empty.",

	justNow:  "Just now",
	minsAgo:  "%dm ago",
	hoursAgo: "%dh ago",
	daysAgo:  "%dd ago",
	monthLabel: func(t time.Time) string {
		return t.Format("Jan 2006")
	},
}

var jaTexts = &texts{
	title:             "成果物",
	allConversations:  "すべての会話",
	thisConversation:  "この会話",
	sessionFilter:     "会話",
	searchPlaceholder: "成果物の名前や作成元を検索",
	refresh:           "更新",
	back:              "一覧に戻る",

	tabAll:   "すべて",
	tabDoc:   "文書",
	tabSheet: "表",
	tabImage: "画像",
	tabWeb:   "Web",
	tabOther: "その他",

	kindPDF:     "PDF",
	kindDoc:     "ドキュメント",
	kindSheet:   "スプレッドシート",
	kindSlide:   "スライド",
	kindImage:   "画像",
	kindWeb:     "Web ページ",
	kindMedia:   "メディア",
	kindArchive: "アーカイブ",

	sectionPinned:  "ピン留め",
	sectionRecent:  "最近",
	sectionEarlier: "それ以前",
	sectionHidden:  "一覧から非表示",

	fromSource:  "作成元：%s",
	updatedTag:  "更新済み",
	missingTag:  "元ファイルなし",
	pinnedBadge: "ピン留め",
	onComputer:  "%s に保存",

	actionPin:         "ピン留め",
	actionUnpin:       "ピン留めを外す",
	actionCopyPath:    "パスをコピー",
	actionOpenSession: "元の会話を開く",
	actionOpenTask:    "関連タスクを開く",
	actionRemove:      "一覧から外す",
	actionRemoveAsk:   "成果物一覧から非表示にします。元のファイルは削除されません。",
	actionRestoreAll:  "すべて元に戻す",

	toastPinned:     "ピン留めしました",
	toastUnpinned:   "ピン留めを外しました",
	toastRemoved:    "一覧から外しました（元のファイルは削除されません）",
	toastRestored:   "非表示にした成果物を元に戻しました",
	toastCopied:     "パスをコピーしました",
	toastRefreshed:  "更新しました",
	toastNotFound:   "成果物が見つかりません",
	toastSaveFailed: "保存できませんでした",

	emptyTitle:        "成果物はまだありません",
	emptyDetail:       "会話やタスクで作成したドキュメント、表、画像、レポートなどがここに集まります。",
	emptyHereTitle:    "この会話の成果物はまだありません",
	reading:           "成果物を探しています…",
	notWhole:          "以前の Agent をまだすべて読み込めていないため、一部が表示されていない場合があります。",
	pictureGroup:      "%s · 画像 %d 件",
	pictureCount:      "%d 件",
	emptyHereDetail:   "この会話で作られたドキュメントや表、画像などがここに表示されます。ほかの会話は上の「すべての会話」から選べます。",
	emptyFilterTitle:  "一致する成果物がありません",
	emptyFilterDetail: "別のキーワードや種類を試してください。",
	errorTitle:        "成果物を読み込めませんでした",
	errorDetail:       "拡張機能に読み取り権限があるか確認して、更新を押してください。",

	hiddenSummary:     "%d 件を一覧から非表示中（元のファイルはそのまま）",
	listCut:           "最新の %d 件を表示しています。古いものは検索か種類で絞り込めます。",
	previewMetaTitle:  "ファイル情報",
	previewSource:     "作成元",
	previewSelf:       "Persona の会話",
	previewComputer:   "保存先のパソコン",
	previewThisHost:   "このパソコン",
	previewLocation:   "元のパソコン上の場所",
	previewUpdated:    "更新日時",
	previewSize:       "サイズ",
	previewTruncated:  "ファイルが長いため先頭部分のみ表示しています。",
	previewRemoteNote: "このファイルは「%s」にあるため、現在は別のパソコンから直接プレビューできません。パスをコピーして開くか、元の会話を確認してください。",
	previewFormatNote: "%s ファイルの直接プレビューにはまだ対応していません。パスをコピーしてパソコンで開いてください。",
	previewBlocked:    "プライバシーとセキュリティ保護のため、この場所のファイルは拡張機能内で読み取れません。",
	previewMissing:    "このパソコン上の元の場所からファイルが見つかりませんでした。",
	previewNoAccess:   "この拡張機能にはまだこのパソコンのファイルを読み取る権限がないため、プレビューを表示できません。ファイルがなくなったわけではありません。プレビューを有効にするには、Persona を動かしているパソコンで下のコマンドを実行するか、管理画面の「拡張機能 › 成果物 › ネットワークと分離」で「サンドボックスで実行」をオフにしてください。",
	previewEmpty:      "このファイルは空です。",

	justNow:  "たった今",
	minsAgo:  "%d 分前",
	hoursAgo: "%d 時間前",
	daysAgo:  "%d 日前",
	monthLabel: func(t time.Time) string {
		return fmt.Sprintf("%d年%d月", t.Year(), int(t.Month()))
	},
}

func textsFor(locale string) *texts {
	l := strings.ToLower(strings.TrimSpace(locale))
	switch {
	case l == "ja" || strings.HasPrefix(l, "ja-") || strings.HasPrefix(l, "ja_"):
		return jaTexts
	case l == "" || l == "zh" || strings.HasPrefix(l, "zh-") || strings.HasPrefix(l, "zh_"):
		return zhHansTexts
	default:
		return enTexts
	}
}

func (t *texts) kindLabel(k ArtifactKind) string {
	switch k {
	case KindPDF:
		return t.kindPDF
	case KindDoc:
		return t.kindDoc
	case KindSheet:
		return t.kindSheet
	case KindSlide:
		return t.kindSlide
	case KindImage:
		return t.kindImage
	case KindWeb:
		return t.kindWeb
	case KindMedia:
		return t.kindMedia
	case KindArchive:
		return t.kindArchive
	default:
		return t.kindDoc
	}
}

func (t *texts) relativeTime(now, at time.Time) string {
	if at.IsZero() {
		return ""
	}
	d := now.Sub(at)
	if d < 0 {
		d = 0
	}
	switch {
	case d < time.Minute:
		return t.justNow
	case d < time.Hour:
		return fmt.Sprintf(t.minsAgo, int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf(t.hoursAgo, int(d.Hours()))
	case d < 7*24*time.Hour:
		return fmt.Sprintf(t.daysAgo, int(d.Hours()/24))
	default:
		return at.Format("01-02")
	}
}
