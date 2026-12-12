package main

import (
	"cmp"
	"context"
	"strings"

	"github.com/nwverse/persona/sdk/go/ext"
	"github.com/nwverse/persona/sdk/go/wire"
)

type setupPage struct {
	key    keyStatus
	locale string
}

func (page *setupPage) render(_ context.Context, request *ext.UIRequest) (*wire.View, error) {
	locale := cmp.Or(request.Locale, page.locale, "zh-Hans")
	label := func(chinese, english string) string {
		if strings.HasPrefix(locale, "zh") {
			return chinese
		}
		return english
	}
	status := wire.Section{}
	switch {
	case page.key != keyReady:
		status.Title = label("先设置本地加密密钥", "Set up your local encryption key")
		if page.key == keyInvalid {
			status.Title = label("密钥格式不正确", "Invalid key format")
		}
		status.Items = []wire.Component{
			{Type: "text", Text: label(
				"生成 32 字节随机密钥，在「设置 › 扩展 › 个人资料库」中填写 64 位十六进制值。不要把密钥发到聊天里。",
				"Generate 32 random bytes and enter the 64 hexadecimal digits in Settings › Extensions › Personal Vault. Never paste the key into chat.")},
			{Type: "text", Text: label(
				"请在设备和 Persona 之外独立备份密钥。升级快照不包含密钥。",
				"Keep a separate backup outside Persona and off this device. Upgrade snapshots do not include the key.")},
		}
		status.Footer = label(
			"后续版本将加密整个资料库。每条记录和每个字段默认从严保护，只有你能在扩展页面选择 L1、L2 或 L3。助手不能降低密级。",
			"The whole vault will be encrypted, with stricter protection by default. Only you will be able to set L1, L2 or L3 for each record and field here. The assistant cannot lower a level.")
	case !deviceFormat.MatchString(string(request.ViewerDeviceID)):
		status.Title = label("无法确认当前设备", "Device not identified")
		status.Items = []wire.Component{{Type: "text", Text: label(
			"请在已配对的设备上重新打开此页面。确认设备身份前不会显示示例。",
			"Reopen this page on a paired device. The sample stays hidden until Persona identifies the device.")}}
	default:
		status.Title = label("密钥已就绪", "Key ready")
		status.Items = []wire.Component{
			{Type: "text", Text: label(
				"密钥格式正确，等待资料库引擎接入。当前版本不能保存资料。",
				"The key format is valid. The vault engine is not connected yet, so you cannot save records.")},
			{Type: "text", Text: label("试着复制这段虚构的示例文本：", "Try copying this fictional sample:")},
			{Type: "code", Text: "VAULT-DEMO\nSample A / Box 42"},
		}
	}
	status.Items = append(status.Items, wire.Component{Type: "button", Title: label("重新检查", "Check again"), Action: &wire.Action{ID: "refresh"}})
	return &wire.View{Title: label("个人资料库", "Personal Vault"), Sections: []wire.Section{status}}, nil
}

func action(_ context.Context, request *ext.UIRequest) (*wire.ActionResult, error) {
	if request.Action != "refresh" {
		return nil, &ext.Error{Code: "invalid", Message: "Unknown action"}
	}
	return nil, nil
}
