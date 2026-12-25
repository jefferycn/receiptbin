package main

// PDF 小票导入：只读 Costco 官网导出的 In-Warehouse Receipt PDF。
//
// 调 pdftotext（poppler-utils）提文本层，走导出格式解析。
// 照片、扫描件、图片 PDF 不在这里处理（v2.16 起移除 OCR）：
// 那些发给助手识别，结构化结果经 POST /api/receipts 入库。
//
// 隐私：导出的 PDF 里含会员号。提文本后立刻去掉会员号相关内容，
// 解析、日志、raw_text、错误信息里都不会出现会员号。

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"time"
)

// pdfTimeout 是单次 pdftotext 的上限：纯提文本很快，60 秒绰绰有余。
const pdfTimeout = 60 * time.Second

// pdftotextBin 是 pdftotext 可执行文件名（PATH 里找；容器内由 apk 装 poppler-utils 提供）。
// 用变量而不用常量，方便测试时换成不存在的路径验证报错。
var pdftotextBin = "pdftotext"

// errNoPDFText 是 PDF 文本层太少（扫描件/图片 PDF）。
var errNoPDFText = errors.New("这个 PDF 里没有可读的文字（可能是扫描件或照片）。照片小票请直接发给助手识别入库，这里只支持官网导出的 PDF")

// isPDFFile 检查文件头是不是 PDF（%PDF，避免扩展名欺骗）。
func isPDFFile(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	head := make([]byte, 4)
	if _, err := f.Read(head); err != nil {
		return false
	}
	return bytes.Equal(head, []byte{'%', 'P', 'D', 'F'})
}

// ExtractPDFText 用 pdftotext -layout 提 PDF 文本，并去掉会员号。
// 文本层太少时返回 errNoPDFText；
// pdftotext 缺失、超时、执行失败时返回明确的错误。
func ExtractPDFText(pdfPath string) (string, error) {
	if _, err := exec.LookPath(pdftotextBin); err != nil {
		return "", fmt.Errorf("服务器未安装 pdftotext，无法读取 PDF")
	}
	ctx, cancel := context.WithTimeout(context.Background(), pdfTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, pdftotextBin, "-layout", pdfPath, "-")
	var out, errBuf bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errBuf
	if err := cmd.Run(); err != nil {
		if ctx.Err() == context.DeadlineExceeded {
			return "", fmt.Errorf("读取 PDF 超时，请重试")
		}
		return "", fmt.Errorf("读取 PDF 失败，请确认文件是 Costco 官网导出的小票 PDF")
	}
	text := stripMemberNumbers(out.String())
	if len(strings.TrimSpace(text)) < 20 {
		return "", errNoPDFText
	}
	return text, nil
}

// ParsePDFReceipt 解析官网导出的 PDF 小票，返回解析结果与解析用的文本。
// 文本层不是导出格式（扫描件自带的 OCR 文本层等）直接报错，
// 让用户把照片发给助手，不再在程序里猜。
func ParsePDFReceipt(pdfPath string) (*ParsedReceipt, string, error) {
	text, err := ExtractPDFText(pdfPath)
	if err != nil {
		return nil, "", err
	}
	if !looksLikeExport(text) {
		return nil, "", fmt.Errorf("这个 PDF 不是官网导出的小票格式。照片或扫描小票请直接发给助手识别入库")
	}
	p, err := ParseExportReceiptText(text)
	if err != nil {
		return nil, "", fmt.Errorf("这个 PDF 不是官网导出的小票格式。照片或扫描小票请直接发给助手识别入库")
	}
	return p, text, nil
}

// looksLikeExport 判断文本层是不是官网导出格式：导出 PDF 有 Member 行、
// 23 位交易条码行或 Whse: 页脚；纸质小票扫描件的文本层没有这些。
// 两种格式的商品行长得很像，不先把关，扫描件会被导出解析器勉强读进去，
// OCR 读错的货号也跟着入库（v2.16 移除照片 OCR 的原因正是这个）。
func looksLikeExport(text string) bool {
	for _, line := range strings.Split(text, "\n") {
		t := strings.TrimSpace(line)
		if strings.EqualFold(t, "Member") || strings.HasPrefix(t, "Whse:") {
			return true
		}
		if len(t) == 23 && isAllDigits(t) {
			return true
		}
	}
	return false
}

// memberLineRe 匹配独立成行的 12 位数字：Costco 会员号是 12 位。
// 交易流水号是 23 位、货号是 3–7 位，都不会误伤。
var memberLineRe = regexp.MustCompile(`^\d{12}$`)

// memberInlineRe 匹配行内独立的 12 位数字（防 "Member 123456789012" 这种同一行写法）。
var memberInlineRe = regexp.MustCompile(`\b\d{12}\b`)

// stripMemberNumbers 去掉文本里的会员号：
//   - "Member" 行本身；
//   - "Member" 下一行如果是纯数字（会员号在下一行）；
//   - 独立成行的 12 位数字；
//   - 行内独立的 12 位数字。
//
// 处理后的文本可安全进解析、日志与 raw_text 存储。
func stripMemberNumbers(text string) string {
	lines := strings.Split(text, "\n")
	out := make([]string, 0, len(lines))
	for i, line := range lines {
		t := strings.TrimSpace(line)
		if strings.EqualFold(t, "Member") {
			continue
		}
		if i > 0 && strings.EqualFold(strings.TrimSpace(lines[i-1]), "Member") && isAllDigits(t) {
			continue
		}
		if memberLineRe.MatchString(t) {
			continue
		}
		line = memberInlineRe.ReplaceAllString(line, "")
		out = append(out, line)
	}
	return strings.Join(out, "\n")
}

// isAllDigits 判断字符串是否全是数字（且非空）。
func isAllDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}
