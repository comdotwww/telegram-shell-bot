package main

import (
	"bytes"
	"fmt"
	"image/png"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"unicode"

	"github.com/fogleman/gg"
	"golang.org/x/image/font"
	"golang.org/x/image/font/gofont/gomono"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/font/sfnt"
)

const (
	fontSize     = 16.0
	lineHeight   = 24.0
	paddingX     = 24.0
	paddingY     = 18.0
	headerHeight = 46.0
	maxImageW    = 1400
)

var ansiRE = regexp.MustCompile(`\x1b\[[0-9;?]*[ -/]*[@-~]`)

// stripANSI 移除输出中的 ANSI 颜色控制码。
func stripANSI(s string) string {
	return ansiRE.ReplaceAllString(s, "")
}

// Renderer 把长文本渲染成终端风格的 PNG。font.Face 不是并发安全的，故用 mu 保护。
type Renderer struct {
	face     font.Face
	mu       sync.Mutex
	maxLines int
}

// NewRenderer 按优先级尝试：自定义字体 → 项目内字体 → 系统中文字体 → 系统等宽字体 → 内置字体。
func NewRenderer(fontPath string, maxLines int) *Renderer {
	r := &Renderer{maxLines: maxLines}

	candidates := []string{}
	if fontPath != "" {
		candidates = append(candidates, fontPath)
	}
	exeDir, _ := os.Executable()
	candidates = append(candidates,
		// CJK 字体集合排在前面：它既包含中文，也包含等宽中文字面。
		"/usr/share/fonts/opentype/noto/NotoSansCJK-Regular.ttc",
		"/usr/share/fonts/opentype/noto/NotoSerifCJK-Regular.ttc",
		filepath.Join(filepath.Dir(exeDir), "fonts", "DejaVuSansMono.ttf"),
		filepath.Join("fonts", "DejaVuSansMono.ttf"),
		"/usr/share/fonts/truetype/dejavu/DejaVuSansMono.ttf",
	)

	for _, path := range candidates {
		if face, err := loadFace(path); err == nil {
			r.face = face
			return r
		}
	}

	// 兜底：x/image 内置的等宽字体，保证在无字体文件的环境也能工作。
	if f, err := opentype.Parse(gomono.TTF); err == nil {
		if face, err := opentype.NewFace(f, faceOptions()); err == nil {
			r.face = face
		}
	}
	return r
}

func faceOptions() *opentype.FaceOptions {
	return &opentype.FaceOptions{Size: fontSize, DPI: 96, Hinting: font.HintingNone}
}

func loadFace(path string) (font.Face, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if f, err := opentype.Parse(data); err == nil {
		if face, err := opentype.NewFace(f, faceOptions()); err == nil {
			return face, nil
		}
	}

	// TTC 字体集合：优先选既包含中文、又是等宽的字面，兼顾中文显示与列对齐。
	col, err := opentype.ParseCollection(data)
	if err != nil {
		return nil, err
	}
	var fallback *sfnt.Font
	for i := 0; i < col.NumFonts(); i++ {
		f, err := col.Font(i)
		if err != nil {
			continue
		}
		idx, err := f.GlyphIndex(nil, '中')
		if err != nil || idx == 0 {
			continue
		}
		name, _ := f.Name(nil, sfnt.NameIDFull)
		if strings.Contains(strings.ToLower(name), "mono") {
			if face, err := opentype.NewFace(f, faceOptions()); err == nil {
				return face, nil
			}
		}
		if fallback == nil {
			fallback = f
		}
	}
	if fallback != nil {
		if face, err := opentype.NewFace(fallback, faceOptions()); err == nil {
			return face, nil
		}
	}
	return nil, fmt.Errorf("字体 %s 中没有可用字面", path)
}

// sanitize 去掉 ANSI 颜色码和不可打印字符，制表符统一展开为 4 空格。
func sanitize(s string) string {
	s = ansiRE.ReplaceAllString(s, "")
	var b strings.Builder
	for _, r := range s {
		switch {
		case r == '\n', r == '\t':
			b.WriteRune(r)
		case unicode.IsControl(r):
			continue
		default:
			b.WriteRune(r)
		}
	}
	return strings.ReplaceAll(b.String(), "\t", "    ")
}

// wrapLine 按像素宽度折行，兼容中文等宽字符。
func (r *Renderer) wrapLine(line string, maxWidth float64) []string {
	if line == "" {
		return []string{""}
	}
	var out []string
	var cur strings.Builder
	width := 0.0
	for _, ch := range line {
		adv, ok := r.face.GlyphAdvance(ch)
		w := float64(adv) / 64.0
		if !ok {
			w = fontSize * 0.7
		}
		if width+w > maxWidth && cur.Len() > 0 {
			out = append(out, cur.String())
			cur.Reset()
			width = 0
		}
		cur.WriteRune(ch)
		width += w
	}
	out = append(out, cur.String())
	return out
}

// Render 将文本转为一张或多张 PNG（每张最多 maxLines 行），返回图片字节切片。
func (r *Renderer) Render(text, title string) ([][]byte, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	clean := sanitize(text)
	rawLines := strings.Split(clean, "\n")
	for len(rawLines) > 0 && strings.TrimSpace(rawLines[len(rawLines)-1]) == "" {
		rawLines = rawLines[:len(rawLines)-1]
	}
	if len(rawLines) == 0 {
		rawLines = []string{"(无输出)"}
	}

	textW := maxImageW - paddingX*2
	var lines []string
	for _, raw := range rawLines {
		lines = append(lines, r.wrapLine(raw, textW)...)
	}

	var images [][]byte
	for start := 0; start < len(lines); start += r.maxLines {
		end := start + r.maxLines
		if end > len(lines) {
			end = len(lines)
		}
		pngBytes, err := r.draw(lines[start:end], title, start+1, end)
		if err != nil {
			return nil, err
		}
		images = append(images, pngBytes)
	}
	return images, nil
}

func (r *Renderer) draw(lines []string, title string, from, to int) ([]byte, error) {
	height := int(headerHeight + paddingY*2 + float64(len(lines))*lineHeight)
	dc := gg.NewContext(maxImageW, height)

	// 背景与外框
	dc.SetHexColor("#0d1117")
	dc.DrawRectangle(0, 0, maxImageW, float64(height))
	dc.Fill()
	dc.SetHexColor("#30363d")
	dc.SetLineWidth(2)
	dc.DrawRectangle(1, 1, maxImageW-2, float64(height)-2)
	dc.Stroke()

	// 标题栏
	dc.SetHexColor("#161b22")
	dc.DrawRectangle(2, 2, maxImageW-4, headerHeight)
	dc.Fill()
	dc.SetHexColor("#58a6ff")
	dc.DrawCircle(paddingX-10, headerHeight/2, 5)
	dc.Fill()
	dc.SetFontFace(r.face)
	dc.SetHexColor("#e6edf3")
	dc.DrawString(title, paddingX, headerHeight/2+fontSize*0.35)
	dc.SetHexColor("#8b949e")
	info := fmt.Sprintf("第 %d-%d 行", from, to)
	w, _ := dc.MeasureString(info)
	dc.DrawString(info, maxImageW-paddingX-w, headerHeight/2+fontSize*0.35)

	// 正文
	dc.SetHexColor("#c9d1d9")
	y := headerHeight + paddingY + fontSize
	for _, line := range lines {
		dc.DrawString(line, paddingX, y)
		y += lineHeight
	}

	var buf bytes.Buffer
	if err := png.Encode(&buf, dc.Image()); err != nil {
		return nil, fmt.Errorf("PNG 编码失败: %w", err)
	}
	return buf.Bytes(), nil
}
