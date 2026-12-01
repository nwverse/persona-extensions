package main

import "strings"

type texts struct {
	title, connection, recentTasks, taskDetail               string
	devices, notReady, viewing, defaultTag, primaryTag       string
	thisPhoneTag                                             string
	online, offline, shellRow, deviceRow                     string
	safetyRow, permissionsRow, transportNote                 string
	shellOn, shellOff, readOnlyPhoneHint                     string
	ready, locked, helperOffline, deviceUnavailable          string
	refresh, refreshDiscovery, back, more, noTasks, noGoal   string
	statusStarting, statusRunning, statusQueued              string
	statusPaused, statusWaitAnswer, statusWaitPhone          string
	statusDone, statusFailed, statusCancelled                string
	goalLabel, progressLabel, questionLabel, answerLabel     string
	reasonLabel, noteLabel, steersLabel                      string
	capabilitiesPrefix, taskMetaFmt, verifiedYes, verifiedNo string

	noDevicesTitle, noDevicesDetail                    string
	noPermissionTitle, noPermissionDetail              string
	offlineGuidance, disabledGuidance                  string
	notReadyGuidanceFmt                                string
	discoverErrorTitle                                 string
	openPhoneSettingsBtn                               string
	openModelSettingsBtn                               string
	extModelRow, extModelDefault, extModelPreferredFmt string
	extDefaultDeviceRow                                string
	extDefaultAutoBadge, extDefaultSetBadge            string
	extDefaultOfflineBadge                             string
	extDefaultAutoDetail                               string
	extDefaultMatchedDetailFmt                         string
	extDefaultOfflineDetailFmt                         string
	testConnBtn, setDefaultBtn                         string
	rowTest, rowSetDefault                             string
	deviceDefaultFmt                                   string
	testOKFmt, testFailFmt, testDisabledFmt            string
	deviceNotFound                                     string
	permA11y, permNotif, permOverlay, permBatt         string
	onWord, offWord                                    string
	otpOnPayOn, otpOnPayOff, otpOffPayOn               string
	otpOffPayOff, safetyReadOnlySubtitleFmt            string
	androidSinglePhoneHint                             string
	androidMultiPhoneHintFmt                           string
	remoteViewerPhoneHint                              string
	extPolicySection                                   string
	extConfirmRow                                      string
	extConfirmOnBadge, extConfirmOffBadge              string
	extConfirmOnDetail, extConfirmOffDetail            string
	extPolicyFooterFmt                                 string
	vdRow                                              string
	vdReadyWirelessBadge, vdReadyShizukuBadge          string
	vdReadyBadge, vdPairedReconnectBadge               string
	vdInactiveBadge                                    string
	vdSubtitleFmt                                      string
}

var locales = map[string]*texts{
	"en": {
		title: "Persona Phone Control Panel", connection: "Phone status & safety gates", recentTasks: "Recent tasks", taskDetail: "Task details",
		devices: "Discovered Android phones", notReady: "Pending setup", viewing: "Viewing", defaultTag: "Default", primaryTag: "Primary",
		thisPhoneTag: "This phone",
		online:       "Online", offline: "Offline", shellRow: "Remote control shell", deviceRow: "Phone runtime",
		safetyRow: "Phone safety gates (read-only)", permissionsRow: "Core permissions (read-only)",
		transportNote:     "Connected over Persona encrypted Hub link. Check model & device ID when multiple phones are linked.",
		shellOn:           "Shell ON",
		shellOff:          "Shell OFF",
		readOnlyPhoneHint: "Read-only here. Enable Remote Screen Control first in that phone's Settings › Connectors › This Phone before changing permissions or safety gates.",
		ready:             "Ready", locked: "Locked / screen off", helperOffline: "Accessibility offline", deviceUnavailable: "Unavailable",
		refresh: "Refresh", refreshDiscovery: "Refresh discovery", back: "Back", more: "Load more", noTasks: "No remote tasks yet.", noGoal: "(untitled task)",
		statusStarting: "Starting", statusRunning: "Running", statusQueued: "Queued",
		statusPaused: "Paused", statusWaitAnswer: "Needs answer", statusWaitPhone: "On phone",
		statusDone: "Done", statusFailed: "Failed", statusCancelled: "Cancelled",
		goalLabel: "Goal", progressLabel: "Progress", questionLabel: "Question", answerLabel: "Answer",
		reasonLabel: "Reason", noteLabel: "Note", steersLabel: "Follow-up instructions",
		capabilitiesPrefix: "Capabilities: ", taskMetaFmt: "Task %s · Conversation %s", verifiedYes: "Verified", verifiedNo: "Unverified",

		noDevicesTitle:             "No online Android phones (offline or control disabled)",
		noDevicesDetail:            "No Persona Android phone is currently connected to Hub (it may be temporarily offline while screen-off/switching networks, or Remote Screen Control is off). Check phone network & Persona App, then open Settings › Connectors › This Phone to enable Remote Screen Control and grant Accessibility/Overlay permissions. No URL, port 8766, or Bearer token is needed.",
		offlineGuidance:            "This phone is currently offline. Check phone network and open Persona App to reconnect, then tap Refresh.",
		disabledGuidance:           "Phone is online, but Remote Screen Control is turned OFF. On that phone, open Settings › Connectors › This Phone and turn on Remote Screen Control.",
		notReadyGuidanceFmt:        "Phone is online but not ready (%s). Open Settings › Connectors › This Phone on that phone to grant missing permissions or unlock the screen, then tap Test connection (Doctor).",
		noPermissionTitle:          "Phone control permission required",
		noPermissionDetail:         "Grant the device.relay:phone_control Hub permission to this extension in Settings › Extensions › Persona Phone, then refresh.",
		discoverErrorTitle:         "Could not discover Persona phones",
		openPhoneSettingsBtn:       "Open 'This phone' settings",
		openModelSettingsBtn:       "Model settings",
		extModelRow:                "Control model",
		extModelDefault:            "Global switch: Settings › Models › Model configuration › extension.persona-phone (or tap the button below to configure preferred models for this extension)",
		extModelPreferredFmt:       "Preferred: %s · Global switch: Settings › Models › Model configuration › extension.persona-phone (or tap below to edit preferred models)",
		extDefaultDeviceRow:        "Default control device",
		extDefaultAutoBadge:        "Auto",
		extDefaultSetBadge:         "Default",
		extDefaultOfflineBadge:     "Offline · Fallback",
		extDefaultAutoDetail:       "Auto-select (origin Android phone › first ready online phone)",
		extDefaultMatchedDetailFmt: "%s (%s) · Configured in Settings › Extensions › Persona Phone",
		extDefaultOfflineDetailFmt: "%s is currently offline; falls back to first ready online phone",
		testConnBtn:                "Test connection (Doctor)",
		setDefaultBtn:              "Set as default",
		rowTest:                    "Test",
		rowSetDefault:              "Set default",
		deviceDefaultFmt:           "Set %s as the default device.",
		testOKFmt:                  "%s connected via Hub · %s",
		testFailFmt:                "%s connection check failed: %s",
		testDisabledFmt:            "%s has Remote Screen Control turned off on the phone (enable in Settings › Connectors › This Phone).",
		deviceNotFound:             "Device is no longer online.",
		permA11y:                   "Accessibility",
		permNotif:                  "OTP Notifications",
		permOverlay:                "Overlay",
		permBatt:                   "Background",
		onWord:                     "ON",
		offWord:                    "OFF",
		otpOnPayOn:                 "OTP ON · Pay Gate ON",
		otpOnPayOff:                "OTP ON · Pay Gate OFF",
		otpOffPayOn:                "OTP OFF · Pay Gate ON",
		otpOffPayOff:               "OTP OFF · Pay Gate OFF",
		safetyReadOnlySubtitleFmt:  "OTP auto-login: %s · Real payment gate: %s (read-only; enable Remote Screen Control in that phone's Settings › Connectors › This Phone to modify)",
		androidSinglePhoneHint:     "Viewing on Android (read-only here). To modify this phone's permissions or safety gates, open Settings › Connectors › This Phone on this phone, enable Remote Screen Control first, then adjust; if this row is another phone (check model & ID above), modify it on that phone.",
		androidMultiPhoneHintFmt:   "Viewing on Android (%d phones online — compare model & device ID above to distinguish this phone from remote phones). Permissions and safety gates are read-only here: open Settings › Connectors › This Phone on the target phone and enable Remote Screen Control first to edit.",
		remoteViewerPhoneHint:      "Remote view (read-only — safety switches cannot be modified remotely). On the target Android phone, open Persona App › Settings › Connectors › This Phone, enable Remote Screen Control first, then adjust permissions and safety gates.",
		extPolicySection:           "Extension policy",
		extConfirmRow:              "Write confirmation card",
		extConfirmOnBadge:          "Confirm ON",
		extConfirmOffBadge:         "Direct dispatch",
		extConfirmOnDetail:         "Ask for approval before dispatching or changing phone tasks.",
		extConfirmOffDetail:        "Dispatch directly; phone payment & CAPTCHA gates still apply.",
		extPolicyFooterFmt:         "Default wait: %ds · Default max steps: %d · Adjust these options on the parent Settings › Extensions › Persona Phone page.",
		vdRow:                      "Background virtual display (read-only)",
		vdReadyWirelessBadge:       "Ready · Wireless ADB",
		vdReadyShizukuBadge:        "Ready · Shizuku",
		vdReadyBadge:               "Ready",
		vdPairedReconnectBadge:     "Paired · Reconnecting",
		vdInactiveBadge:            "Inactive (foreground)",
		vdSubtitleFmt:              "active=%t · wireless_adb_paired=%t · shizuku_ready=%t (configure in phone Settings › Connectors › This Phone)",
	},
	"zh-Hans": {
		title: "手机操控控制台", connection: "手机状态与安全门禁", recentTasks: "最近任务", taskDetail: "任务详情",
		devices: "自动发现的 Persona 手机", notReady: "待授权", viewing: "当前查看", defaultTag: "默认", primaryTag: "主手机",
		thisPhoneTag: "本机",
		online:       "在线", offline: "离线", shellRow: "受控壳总开关", deviceRow: "手机运行状态",
		safetyRow: "手机端安全门禁（只读）", permissionsRow: "三项核心权限（只读）",
		transportNote:     "通过已配对的 Persona 连接自动发现手机；多机时可按型号与设备 ID 区分。",
		shellOn:           "已开启",
		shellOff:          "未开启",
		readOnlyPhoneHint: "此处仅只读展示，需在对应手机的「设置 › 连接器 › 这台手机」中先开启「远程屏幕操控」后修改权限与安全门禁。",
		ready:             "就绪", locked: "锁屏 / 息屏", helperOffline: "无障碍未开启", deviceUnavailable: "不可用",
		refresh: "刷新", refreshDiscovery: "刷新发现", back: "返回", more: "加载更多", noTasks: "暂无远程任务。", noGoal: "（未命名任务）",
		statusStarting: "启动中", statusRunning: "执行中", statusQueued: "排队中",
		statusPaused: "已暂停", statusWaitAnswer: "等待回答", statusWaitPhone: "需手机处理",
		statusDone: "已完成", statusFailed: "失败", statusCancelled: "已取消",
		goalLabel: "目标", progressLabel: "进度", questionLabel: "追问", answerLabel: "结果",
		reasonLabel: "原因", noteLabel: "提示", steersLabel: "追加指示",
		capabilitiesPrefix: "受控壳能力：", taskMetaFmt: "任务 %s · 会话 %s", verifiedYes: "已核验", verifiedNo: "未核验",

		noDevicesTitle:             "当前无在线安卓手机（暂离线或未开启远程操控）",
		noDevicesDetail:            "当前暂无安卓手机在线连接 Hub（可能因息屏切网短暂离线，或手机端尚未开启远程操控开关）。请先检查手机网络并打开 Persona App；若已联网，请进入「设置 › 连接器 › 这台手机」开启「远程屏幕操控」，并授予无障碍、悬浮窗与通知权限。无需填写 URL、8766 端口或 Bearer Token。",
		offlineGuidance:            "该手机当前处于离线状态。请检查手机网络并打开 Persona App，等待自动重连后点击「刷新发现」。",
		disabledGuidance:           "该手机已在线，但「远程屏幕操控」总开关处于关闭状态。请在对应手机进入「设置 › 连接器 › 这台手机」开启「远程屏幕操控」。",
		notReadyGuidanceFmt:        "该手机已在线但尚未就绪（%s）。请在对应手机「设置 › 连接器 › 这台手机」补齐无障碍/悬浮窗等权限或解锁屏幕后，点击「测试连通（Doctor）」验证。",
		noPermissionTitle:          "需要授予手机远控权限",
		noPermissionDetail:         "请在「设置 › 扩展 › Persona 手机操控」中批准本扩展的 device.relay:phone_control 权限后点击刷新。",
		discoverErrorTitle:         "无法获取在线手机列表",
		openPhoneSettingsBtn:       "打开「这台手机」设置",
		openModelSettingsBtn:       "配置操控模型",
		extModelRow:                "操控模型",
		extModelDefault:            "设置 › 模型 › 模型配置 › extension.persona-phone（或点下方按钮配置本扩展优先模型）",
		extModelPreferredFmt:       "优先模型：%s · 全局切换：设置 › 模型 › 模型配置 › extension.persona-phone（或点下方按钮配置本扩展优先模型）",
		extDefaultDeviceRow:        "默认操控设备",
		extDefaultAutoBadge:        "自动选择",
		extDefaultSetBadge:         "已设默认",
		extDefaultOfflineBadge:     "离线回退",
		extDefaultAutoDetail:       "自动路由（发起端安卓机优先 › 在线首位就绪手机）",
		extDefaultMatchedDetailFmt: "%s（%s）· 可在扩展设置或上方设备列表调整",
		extDefaultOfflineDetailFmt: "已配置「%s」但当前离线，自动回退至在线首位就绪手机",
		testConnBtn:                "测试连通（Doctor）",
		setDefaultBtn:              "设为默认",
		rowTest:                    "测试连通",
		rowSetDefault:              "设为默认",
		deviceDefaultFmt:           "已将 %s 设为默认设备。",
		testOKFmt:                  "%s 连通正常（Hub 加密长连接）· %s",
		testFailFmt:                "%s 连通检测失败：%s",
		testDisabledFmt:            "%s 尚未开启手机端「远程屏幕操控」总开关（请在对应手机「设置 › 连接器 › 这台手机」开启）。",
		deviceNotFound:             "该手机已离线或不可见。",
		permA11y:                   "无障碍",
		permNotif:                  "通知验证码",
		permOverlay:                "悬浮窗",
		permBatt:                   "后台保活",
		onWord:                     "开",
		offWord:                    "关",
		otpOnPayOn:                 "OTP 开 · 付款拦截 开",
		otpOnPayOff:                "OTP 开 · 付款拦截 关",
		otpOffPayOn:                "OTP 关 · 付款拦截 开",
		otpOffPayOff:               "OTP 关 · 付款拦截 关",
		safetyReadOnlySubtitleFmt:  "OTP 自动登录：%s · 真实付款拦截：%s（仅只读；需在对应手机「设置 › 连接器 › 这台手机」先开启远程屏幕操控后修改）",
		androidSinglePhoneHint:     "当前在手机端查看（此处仅只读展示）。如需修改本机权限或安全门禁，请前往本机「设置 › 连接器 › 这台手机」先开启「远程屏幕操控」后再修改；若上方型号与设备 ID 对应另一台手机，请在对应手机上修改。",
		androidMultiPhoneHintFmt:   "当前在手机端查看（共 %d 台在线手机，请按上方型号与设备 ID 区分本机与远端手机）。此处权限与安全门禁仅只读展示，需在对应手机的「设置 › 连接器 › 这台手机」中先开启「远程屏幕操控」后修改。",
		remoteViewerPhoneHint:      "当前为远端查看（此处仅只读展示，不支持远程篡改门禁）。请在对应安卓手机的 Persona App 进入「设置 › 连接器 › 这台手机」，先开启「远程屏幕操控」后再修改权限与安全门禁。",
		extPolicySection:           "模型与策略",
		extConfirmRow:              "写操作确认卡",
		extConfirmOnBadge:          "已开启",
		extConfirmOffBadge:         "直接下发",
		extConfirmOnDetail:         "派发或修改任务前先在手机上弹出确认卡。",
		extConfirmOffDetail:        "直接下发任务；手机端支付与验证码门禁仍然生效。",
		extPolicyFooterFmt:         "默认等待：%d 秒 · 默认最大步数：%d 步 · 返回上一级「设置 › 扩展 › Persona 手机操控」即可调整确认卡、默认等待与最大步数配置。",
		vdRow:                      "后台虚拟屏（只读）",
		vdReadyWirelessBadge:       "已就绪 · 无线调试",
		vdReadyShizukuBadge:        "已就绪 · Shizuku",
		vdReadyBadge:               "已就绪",
		vdPairedReconnectBadge:     "已配对 · 待重连",
		vdInactiveBadge:            "未激活（前台降级）",
		vdSubtitleFmt:              "运行中=%t · 无线调试已配对=%t · Shizuku=%t（在手机「设置 › 连接器 › 这台手机」配对或切换）",
	},
}

func textsFor(locale string) *texts {
	if t := locales[locale]; t != nil {
		return t
	}
	if strings.HasPrefix(locale, "zh") {
		return locales["zh-Hans"]
	}
	if i := strings.IndexAny(locale, "-_"); i > 0 {
		if t := locales[locale[:i]]; t != nil {
			return t
		}
	}
	return locales["en"]
}
