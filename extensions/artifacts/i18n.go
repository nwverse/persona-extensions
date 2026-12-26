package main

import (
	"fmt"
	"strings"
	"time"
)

// texts holds every user-facing string in en, zh-Hans, and ja.
type texts struct {
	title             string
	searchPlaceholder string
	refresh           string
	back              string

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

	updatedTag  string
	missingTag  string
	pinnedBadge string
	onComputer  string // %s -> computer display name

	actionPin        string
	actionUnpin      string
	actionCopyPath   string
	actionRemove     string
	actionRemoveAsk  string
	actionRestoreAll string

	toastPinned     string
	toastUnpinned   string
	toastRemoved    string
	toastRestored   string
	toastCopied     string
	toastRefreshed  string
	toastNotFound   string
	toastSaveFailed string

	emptyTitle         string
	reading            string
	emptyDetail        string
	emptyNowhereTitle  string // no conversation beside the panel
	emptyNowhereDetail string
	emptyFilterTitle   string
	emptyFilterDetail  string
	errorTitle         string
	errorDetail        string
	closedTitle        string // the hub does not let the extension read the conversation
	closedDetail       string
	blindTitle         string // the tool calls of a Persona conversation are not given
	blindDetail        string

	hiddenSummary     string // %d -> count
	listCut           string // %d -> count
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
	searchPlaceholder: "搜索成品名称",
	refresh:           "刷新",
	back:              "返回列表",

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

	updatedTag:  "已更新",
	missingTag:  "原文件已移除",
	pinnedBadge: "已置顶",
	onComputer:  "位于 %s",

	actionPin:        "置顶",
	actionUnpin:      "取消置顶",
	actionCopyPath:   "复制路径",
	actionRemove:     "从列表移出",
	actionRemoveAsk:  "仅从「产物」列表隐藏，不会删除原文件。",
	actionRestoreAll: "恢复全部",

	toastPinned:     "已置顶",
	toastUnpinned:   "已取消置顶",
	toastRemoved:    "已从列表移出（不会删除原文件）",
	toastRestored:   "已恢复移出的成品",
	toastCopied:     "已复制路径",
	toastRefreshed:  "已刷新",
	toastNotFound:   "找不到这个成品",
	toastSaveFailed: "未能保存，请稍后再试",

	emptyTitle:         "这个会话还没有成品",
	reading:            "正在查找这里的成品…",
	emptyDetail:        "这个会话做出的文档、表格、图片等文件会出现在这里。派给 Agent 做的，在那个 Agent 的会话里看。",
	emptyNowhereTitle:  "先打开一个会话",
	emptyNowhereDetail: "在会话旁打开「产物」，这里会列出那个会话做出的文件。",
	emptyFilterTitle:   "没有符合条件的成品",
	emptyFilterDetail:  "换个关键词试试。",
	errorTitle:         "暂时无法读取产物",
	errorDetail:        "请确认扩展已获得只读权限，然后点刷新重试。",
	closedTitle:        "「产物」读不到这个会话",
	closedDetail:       "Persona 没有把这个会话给扩展看，所以不知道它做过哪些文件。多半是会话涉及健康、财务等个人信息，可以在扩展设置里「产物」的「可读取的个人信息」中允许。已经允许的，会话刚回复完时也可能暂时读不到，稍后会自动重试。",
	blindTitle:         "读不到这个会话的操作记录",
	blindDetail:        "所以不知道哪些文件是它自己做的。多半是会话太久没用，已不在列表里。",

	hiddenSummary:     "已从列表移出 %d 项（原文件未受影响）",
	listCut:           "这里显示最近 %d 个。更早的可以搜索。",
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
	searchPlaceholder: "Search by name",
	refresh:           "Refresh",
	back:              "Back to list",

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

	updatedTag:  "Updated",
	missingTag:  "File removed",
	pinnedBadge: "Pinned",
	onComputer:  "On %s",

	actionPin:        "Pin",
	actionUnpin:      "Unpin",
	actionCopyPath:   "Copy path",
	actionRemove:     "Remove from list",
	actionRemoveAsk:  "Hide from the Artifacts list only. The original file will not be deleted.",
	actionRestoreAll: "Restore all",

	toastPinned:     "Pinned",
	toastUnpinned:   "Unpinned",
	toastRemoved:    "Removed from list (original file untouched)",
	toastRestored:   "Restored removed items",
	toastCopied:     "Path copied",
	toastRefreshed:  "Refreshed",
	toastNotFound:   "Artifact not found",
	toastSaveFailed: "Could not save changes",

	emptyTitle:         "Nothing made here yet",
	reading:            "Looking for files…",
	emptyDetail:        "Documents, spreadsheets, images and other files made in this conversation show up here. What an Agent made is in that Agent's session.",
	emptyNowhereTitle:  "Open a conversation first",
	emptyNowhereDetail: "Artifacts lists the files made in the conversation it is opened beside.",
	emptyFilterTitle:   "No matching artifacts",
	emptyFilterDetail:  "Try a different keyword.",
	errorTitle:         "Could not load artifacts",
	errorDetail:        "Check that the extension has read-only permissions, then tap Refresh.",
	closedTitle:        "Artifacts cannot read this conversation",
	closedDetail:       "Persona does not show this conversation to extensions, so what was made here is unknown. Usually it has personal information such as health or finance. You can allow it in the settings of the Artifacts extension, under Personal information it may read. If you already did, this can also show for a moment after a reply; it tries again by itself.",
	blindTitle:         "The steps of this conversation cannot be read",
	blindDetail:        "So it is unknown which files it made itself. Usually the conversation has not been used for long and is no longer listed.",

	hiddenSummary:     "%d items removed from list (original files untouched)",
	listCut:           "Showing the latest %d. Search to find older ones.",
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
	searchPlaceholder: "成果物の名前を検索",
	refresh:           "更新",
	back:              "一覧に戻る",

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

	updatedTag:  "更新済み",
	missingTag:  "元ファイルなし",
	pinnedBadge: "ピン留め",
	onComputer:  "%s に保存",

	actionPin:        "ピン留め",
	actionUnpin:      "ピン留めを外す",
	actionCopyPath:   "パスをコピー",
	actionRemove:     "一覧から外す",
	actionRemoveAsk:  "成果物一覧から非表示にします。元のファイルは削除されません。",
	actionRestoreAll: "すべて元に戻す",

	toastPinned:     "ピン留めしました",
	toastUnpinned:   "ピン留めを外しました",
	toastRemoved:    "一覧から外しました（元のファイルは削除されません）",
	toastRestored:   "非表示にした成果物を元に戻しました",
	toastCopied:     "パスをコピーしました",
	toastRefreshed:  "更新しました",
	toastNotFound:   "成果物が見つかりません",
	toastSaveFailed: "保存できませんでした",

	emptyTitle:         "この会話の成果物はまだありません",
	reading:            "成果物を探しています…",
	emptyDetail:        "この会話で作られたドキュメントや表、画像などがここに表示されます。Agent が作ったものは、その Agent の会話にあります。",
	emptyNowhereTitle:  "先に会話を開いてください",
	emptyNowhereDetail: "会話の横で「成果物」を開くと、その会話で作られたファイルが表示されます。",
	emptyFilterTitle:   "一致する成果物がありません",
	emptyFilterDetail:  "別のキーワードを試してください。",
	errorTitle:         "成果物を読み込めませんでした",
	errorDetail:        "拡張機能に読み取り権限があるか確認して、更新を押してください。",
	closedTitle:        "「成果物」はこの会話を読めません",
	closedDetail:       "Persona がこの会話を拡張機能に見せていないため、ここで何が作られたかは分かりません。多くは健康や財務などの個人情報を含む会話です。拡張機能「成果物」の設定の「読み取れる個人情報」で許可できます。許可済みでも、返信の直後は一時的に読めないことがあり、自動で再試行します。",
	blindTitle:         "この会話の操作記録を読めません",
	blindDetail:        "そのため、どのファイルをこの会話が作ったか分かりません。長く使われておらず、一覧にない会話で起こります。",

	hiddenSummary:     "%d 件を一覧から非表示中（元のファイルはそのまま）",
	listCut:           "最新の %d 件を表示しています。古いものは検索できます。",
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
