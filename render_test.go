package main

import (
	"bytes"
	"fmt"
	"image/png"
	"strings"
	"testing"
)

func TestRendererProducesChunkedPNG(t *testing.T) {
	r := NewRenderer("", 5)
	if r.face == nil {
		t.Fatal("未能加载任何字体")
	}

	var text strings.Builder
	for i := 0; i < 60; i++ {
		fmt.Fprintf(&text, "第 %d 行 中文测试 abcdefghijklmnopqrstuvwxyz\n", i)
	}

	images, err := r.Render(text.String(), "测试标题")
	if err != nil {
		t.Fatalf("渲染失败: %v", err)
	}
	if len(images) != 12 {
		t.Fatalf("应切成 12 张，实际 %d 张", len(images))
	}
	for i, data := range images {
		cfg, err := png.DecodeConfig(bytes.NewReader(data))
		if err != nil {
			t.Fatalf("第 %d 张不是合法 PNG: %v", i+1, err)
		}
		if cfg.Width != maxImageW || cfg.Height <= 0 {
			t.Fatalf("第 %d 张尺寸异常: %+v", i+1, cfg)
		}
	}
}

func TestStripANSI(t *testing.T) {
	got := stripANSI("\x1b[31m红色\x1b[0m normal")
	if got != "红色 normal" {
		t.Fatalf("ANSI 未清除: %q", got)
	}
}
