package artifacts

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/csh0101/loopback/server/internal/protocol"
)

// MaxNameBytes 是规范化文件名的 UTF-8 字节上限（SPEC §4.2 文件名规范化）。
const MaxNameBytes = 120

// DefaultName 是规范化结果为空时使用的文件名（SPEC §4.2）。
const DefaultName = "artifact"

// maxExtBytes 是截断时会被保留的扩展名（含点）的最大字节数；更长的“扩展名”不当作扩展名。
const maxExtBytes = 16

func normalizeFileName(name string) string {
	name = strings.ToValidUTF8(name, "")
	// 只取 basename：最后一个 / 之后的部分（§4.2）。
	if i := strings.LastIndexByte(name, '/'); i >= 0 {
		name = name[i+1:]
	}
	var b strings.Builder
	for _, r := range name {
		if r == '/' || r == ':' || r == 0 || unicode.IsControl(r) || isBidiControl(r) {
			continue
		}
		b.WriteRune(r)
	}
	name = strings.TrimSpace(b.String())
	if name == "." || name == ".." || name == "" {
		return DefaultName
	}
	if len(name) <= MaxNameBytes {
		return name
	}
	ext := ""
	if i := strings.LastIndexByte(name, '.'); i > 0 && len(name)-i <= maxExtBytes {
		ext = name[i:]
	}
	base := truncateUTF8(name[:len(name)-len(ext)], MaxNameBytes-len(ext))
	out := strings.TrimSpace(base) + ext
	if out == "" {
		return DefaultName
	}
	return out
}

// isBidiControl 报告 r 是否为双向文本控制符（U+200E、U+200F、U+202A–U+202E、U+2066–U+2069）。
// 它们能让 “txt.app” 显示成 “ppa.txt”，与控制字符一样去掉（§4.2、§17.5）。
func isBidiControl(r rune) bool {
	switch {
	case r == 0x200E, r == 0x200F, r == 0x061C:
		return true
	case r >= 0x202A && r <= 0x202E:
		return true
	case r >= 0x2066 && r <= 0x2069:
		return true
	}
	return false
}

// truncateUTF8 截到不超过 n 字节，且不切断码点。
func truncateUTF8(s string, n int) string {
	if n <= 0 {
		return ""
	}
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

// utiInfo 是一个 UTI 及其直接父类型（只列与判断有关的那条链）。
type utiInfo struct {
	parent string
}

// utiTree 是服务端使用的 UTI 一致性（conformance）表，只覆盖判断 open_policy 需要的类型（§13.3、§17.5）。
// 服务不调用系统的 UTType，所以用这张静态表；不在表里的类型按 public.data 处理（reveal_only）。
var utiTree = map[string]utiInfo{
	"public.data":    {""},
	"public.content": {"public.data"},
	"public.text":    {"public.content"},
	"public.plain-text": {
		"public.text",
	},
	"public.utf8-plain-text":      {"public.plain-text"},
	"public.log":                  {"public.plain-text"},
	"net.daringfireball.markdown": {"public.plain-text"},
	"public.json":                 {"public.text"},
	"public.source-code":          {"public.plain-text"},
	"public.script":               {"public.source-code"},
	"public.shell-script":         {"public.script"},
	"com.apple.terminal.shell-script": {
		"public.shell-script",
	},
	"public.python-script":           {"public.script"},
	"public.ruby-script":             {"public.script"},
	"public.perl-script":             {"public.script"},
	"com.netscape.javascript-source": {"public.script"},
	"com.apple.applescript.text":     {"public.script"},
	"public.html":                    {"public.text"},
	"public.xml":                     {"public.text"},
	"public.comma-separated-values-text": {
		"public.text",
	},
	"public.image":                 {"public.data"},
	"public.png":                   {"public.image"},
	"public.jpeg":                  {"public.image"},
	"com.compuserve.gif":           {"public.image"},
	"public.tiff":                  {"public.image"},
	"public.heic":                  {"public.image"},
	"com.microsoft.bmp":            {"public.image"},
	"org.webmproject.webp":         {"public.image"},
	"public.svg-image":             {"public.image"},
	"com.adobe.pdf":                {"public.data"},
	"public.audiovisual-content":   {"public.data"},
	"public.movie":                 {"public.audiovisual-content"},
	"com.apple.quicktime-movie":    {"public.movie"},
	"public.mpeg-4":                {"public.movie"},
	"com.apple.m4v-video":          {"public.movie"},
	"public.audio":                 {"public.audiovisual-content"},
	"public.mp3":                   {"public.audio"},
	"com.apple.m4a-audio":          {"public.audio"},
	"com.microsoft.waveform-audio": {"public.audio"},
	"public.aiff-audio":            {"public.audio"},
	"org.xiph.flac":                {"public.audio"},
	"public.zip-archive":           {"public.data"},
	"com.sun.java-archive":         {"public.zip-archive"},
	"com.apple.application-bundle": {"public.data"},
	"com.apple.installer-package-archive": {
		"public.data",
	},
	"com.apple.disk-image-udif":       {"public.data"},
	"com.apple.terminal.session":      {"public.data"},
	"com.apple.web-internet-location": {"public.data"},
	"com.apple.internet-location":     {"public.data"},
	"com.apple.file-internet-location": {
		"public.data",
	},
	"com.apple.automator-workflow": {"public.data"},
	"com.apple.mobileconfig":       {"public.data"},
	"public.unix-executable":       {"public.data"},
}

// utiDenied 是即使从属白名单类型也一律 reveal_only 的类型族（§17.5：回环永远不执行成果文件）。
// 脚本在默认应用里可能被直接执行；SVG 在 Quick Look 中由网页引擎渲染。
var utiDenied = []string{"public.script", "public.svg-image", "public.html"}

// extUTI 是扩展名（小写，不含点）到 UTI 的映射。
var extUTI = map[string]string{
	"txt": "public.plain-text", "text": "public.plain-text", "log": "public.log",
	"md": "net.daringfireball.markdown", "markdown": "net.daringfireball.markdown",
	"json": "public.json",
	"c":    "public.source-code", "h": "public.source-code", "go": "public.source-code", "swift": "public.source-code",
	"sh": "public.shell-script", "bash": "public.shell-script", "zsh": "public.shell-script",
	"command": "com.apple.terminal.shell-script", "tool": "com.apple.terminal.shell-script",
	"py": "public.python-script", "rb": "public.ruby-script", "pl": "public.perl-script",
	"js": "com.netscape.javascript-source", "applescript": "com.apple.applescript.text", "scpt": "com.apple.applescript.text",
	"html": "public.html", "htm": "public.html", "xhtml": "public.html", "xml": "public.xml",
	"csv": "public.comma-separated-values-text",
	"png": "public.png", "jpg": "public.jpeg", "jpeg": "public.jpeg", "gif": "com.compuserve.gif",
	"tif": "public.tiff", "tiff": "public.tiff", "heic": "public.heic", "bmp": "com.microsoft.bmp",
	"webp": "org.webmproject.webp", "svg": "public.svg-image",
	"pdf": "com.adobe.pdf",
	"mov": "com.apple.quicktime-movie", "mp4": "public.mpeg-4", "m4v": "com.apple.m4v-video",
	"mp3": "public.mp3", "m4a": "com.apple.m4a-audio", "wav": "com.microsoft.waveform-audio",
	"aif": "public.aiff-audio", "aiff": "public.aiff-audio", "flac": "org.xiph.flac",
	"zip": "public.zip-archive", "jar": "com.sun.java-archive",
	"app": "com.apple.application-bundle", "pkg": "com.apple.installer-package-archive",
	"mpkg": "com.apple.installer-package-archive", "dmg": "com.apple.disk-image-udif",
	"terminal": "com.apple.terminal.session", "webloc": "com.apple.web-internet-location",
	"inetloc": "com.apple.internet-location", "fileloc": "com.apple.file-internet-location",
	"workflow": "com.apple.automator-workflow", "mobileconfig": "com.apple.mobileconfig",
}

// UTIForName 按规范化文件名的扩展名推断 UTI（SPEC §4.1.5 uti、§13.3）。没有扩展名或扩展名未知时返回 public.data。
func UTIForName(name string) string {
	i := strings.LastIndexByte(name, '.')
	if i < 0 || i == len(name)-1 {
		return "public.data"
	}
	if u, ok := extUTI[strings.ToLower(name[i+1:])]; ok {
		return u
	}
	return "public.data"
}

// conformsTo 报告 uti 是否等于 target 或是它的子类型（按 utiTree）。
func conformsTo(uti, target string) bool {
	for seen := 0; uti != "" && seen < 32; seen++ {
		if uti == target {
			return true
		}
		info, ok := utiTree[uti]
		if !ok {
			return false
		}
		uti = info.parent
	}
	return false
}

func openPolicyFor(uti string, execBit bool) protocol.OpenPolicy {
	if execBit {
		return protocol.OpenRevealOnly
	}
	for _, d := range utiDenied {
		if conformsTo(uti, d) {
			return protocol.OpenRevealOnly
		}
	}
	for _, w := range PreviewUTIs {
		if conformsTo(uti, w) {
			return protocol.OpenPreview
		}
	}
	return protocol.OpenRevealOnly
}
