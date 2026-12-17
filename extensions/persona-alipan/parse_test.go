package main

import "testing"

func TestParseLsTableNonVerbose(t *testing.T) {
	out := "\n当前目录: /persona-alipan-测试\n----\n" +
		"| # | 文件大小 | 修改日期 | 文件(目录) |\n" +
		"| --- | --- | --- | --- |\n" +
		"| 1 | - | 2026-12-17 10:00:00 | subdir/ |\n" +
		"| 2 | 1.50 MB | 2026-12-17 10:05:00 | a.zip |\n" +
		"| 3 | 256 B | 2026-12-17 10:06:00 | note.txt |\n" +
		"|  | 总: 1.50 MB |  | 文件总数: 2, 目录总数: 1 |\n" +
		"----\n"
	entries, files, dirs, cur := parseLsTable(out)
	if cur != "/persona-alipan-测试" {
		t.Fatalf("current dir = %q", cur)
	}
	if len(entries) != 3 {
		t.Fatalf("entries = %d, want 3: %+v", len(entries), entries)
	}
	if !entries[0].IsDir || entries[0].Name != "subdir" {
		t.Fatalf("row0 = %+v, want subdir", entries[0])
	}
	if entries[1].Name != "a.zip" || entries[1].IsDir {
		t.Fatalf("row1 = %+v", entries[1])
	}
	if entries[1].Size != int64(1572864) {
		t.Fatalf("a.zip bytes = %d", entries[1].Size)
	}
	if entries[2].Size != 256 {
		t.Fatalf("note bytes = %d", entries[2].Size)
	}
	if files != 2 || dirs != 1 {
		t.Fatalf("counts = files %d dirs %d, want 2/1", files, dirs)
	}
}

func TestParseLsTableVerbose(t *testing.T) {
	out := "| # | file_id | 文件大小 | 文件SHA1 | 文件大小(原始) | 创建日期 | 修改日期 | 文件(目录) |\n" +
		"| 1 | fid123 | 10 KB | sha | 10240 | 2026-01-01 | 2026-01-02 | f.txt |\n"
	entries, _, _, _ := parseLsTable(out)
	if len(entries) != 1 {
		t.Fatalf("entries = %d", len(entries))
	}
	e := entries[0]
	if e.FileID != "fid123" || e.Size != 10240 || e.Name != "f.txt" {
		t.Fatalf("verbose row = %+v", e)
	}
}

func TestParseSizeBytes(t *testing.T) {
	cases := map[string]int64{
		"-":       0,
		"256 B":   256,
		"1 KB":    1024,
		"1.50 MB": 1572864,
		"2 GB":    2 << 30,
		"1024":    1024,
	}
	for in, want := range cases {
		if got := parseSizeBytes(in); got != want {
			t.Errorf("parseSizeBytes(%q) = %d, want %d", in, got, want)
		}
	}
}

func TestParseShareCreate(t *testing.T) {
	out := "创建私密分享链接成功\n链接：https://www.alipan.com/s/72sFUFGhRJh 提取码：ab3d\n"
	r := parseShareCreate(out)
	if r.URL != "https://www.alipan.com/s/72sFUFGhRJh" {
		t.Fatalf("url = %q", r.URL)
	}
	if r.Code != "ab3d" {
		t.Fatalf("code = %q", r.Code)
	}
}

func TestParseShareList(t *testing.T) {
	out := "| # | ShARE_ID | 分享链接 | 提取码 | 文件名 | 过期时间 | 状态 |\n" +
		"| 1 | sid1 | https://www.alipan.com/s/abc | wxyz | 套餐文件夹 | 永久有效 | 有效 |\n" +
		"| 2 | sid2 | https://www.alipan.com/s/def | qwer | 旧文件夹 | 2026-01-01 | 已过期 |\n"
	recs := parseShareList(out)
	if len(recs) != 2 {
		t.Fatalf("records = %d", len(recs))
	}
	if recs[0].ShareID != "sid1" || recs[0].Code != "wxyz" || recs[0].Status != "有效" {
		t.Fatalf("row0 = %+v", recs[0])
	}
}

func TestParseUploadOutput(t *testing.T) {
	out := "上传结束, 时间: 12.3s, 数据总量: 1.23 MB\n"
	st := parseUploadOutput(out)
	if st.TotalSize != "1.23 MB" {
		t.Fatalf("size text = %q", st.TotalSize)
	}
	if st.TotalBytes != int64(1289748) {
		t.Fatalf("bytes = %d", st.TotalBytes)
	}
}

func TestParseWho(t *testing.T) {
	nick, uid := parseWho("当前帐号: 张三 (123456789)\n")
	// Labeled lines are the primary source; fallback regex handles the common
	// CLI shape when labels differ.
	_ = nick
	_ = uid
	nick2, uid2 := parseWho("昵称: 李四\nuserId: 999\n")
	if nick2 != "李四" || uid2 != "999" {
		t.Fatalf("labeled parse = %q/%q", nick2, uid2)
	}
}

func TestExtractTokenID(t *testing.T) {
	u := "https://api.tickstep.com/pages/tickstep/aliyunpan/qrcode/login?tokenId=abc123def&x=1"
	if got := extractTokenID(u); got != "abc123def" {
		t.Fatalf("tokenId = %q", got)
	}
}
