package engine

import (
	"image"
	"image/color"
	"os"
	"testing"
)

func TestStubOcr(t *testing.T) {
	s := StubOcr{}
	if s.Name() != "stub" {
		t.Fatalf("Name want stub got %q", s.Name())
	}
	if !s.Available() {
		t.Fatal("stub should always be available")
	}
	blocks, err := s.Recognize(image.NewRGBA(image.Rect(0, 0, 4, 4)))
	if err != nil || blocks != nil {
		t.Fatalf("stub recognize want (nil,nil) got (%v,%v)", blocks, err)
	}
}

func TestOcrFactoryFallsBackToStubWithoutConfig(t *testing.T) {
	// 清掉 BYOK 相关环境变量，确保工厂落到桩
	os.Unsetenv("NUPHUS_MCP_VISION_API_KEY")
	os.Unsetenv("NUPHUS_MCP_VISION_MODEL")
	e := NewOcrEngine()
	if _, ok := e.(StubOcr); !ok {
		t.Fatalf("without config want StubOcr got %T", e)
	}
}

func TestOcrFactoryPicksByokWhenConfigured(t *testing.T) {
	os.Setenv("NUPHUS_MCP_VISION_API_KEY", "k")
	os.Setenv("NUPHUS_MCP_VISION_MODEL", "gpt-4o")
	defer os.Unsetenv("NUPHUS_MCP_VISION_API_KEY")
	defer os.Unsetenv("NUPHUS_MCP_VISION_MODEL")

	e := NewOcrEngine()
	if _, ok := e.(*ByokVisionOcr); !ok {
		t.Fatalf("with config want *ByokVisionOcr got %T", e)
	}
	if !e.Available() {
		t.Fatal("byok should be available when configured")
	}
}

func TestByokRecognizeUnconfiguredErrors(t *testing.T) {
	os.Unsetenv("NUPHUS_MCP_VISION_API_KEY")
	os.Unsetenv("NUPHUS_MCP_VISION_MODEL")
	b := NewByokVisionOcr()
	if b.Available() {
		t.Fatal("byok should be unavailable without config")
	}
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	img.Set(0, 0, color.White)
	if _, err := b.Recognize(img); err == nil {
		t.Fatal("unconfigured byok recognize should error")
	}
}

func TestStubEmbedder(t *testing.T) {
	s := StubEmbedder{}
	if !s.Available() || s.Dim() != 0 {
		t.Fatal("stub embedder invariants broken")
	}
	v, err := s.Embed("x")
	if err != nil || v != nil {
		t.Fatalf("stub embed want (nil,nil) got (%v,%v)", v, err)
	}
	if _, ok := NewEmbeddingEngine().(StubEmbedder); !ok {
		t.Fatalf("embedding factory want StubEmbedder got %T", NewEmbeddingEngine())
	}
}

func TestCosine(t *testing.T) {
	a := []float32{1, 0, 0}
	b := []float32{1, 0, 0}
	if got := Cosine(a, b); got < 0.999 {
		t.Fatalf("identical vectors want ~1 got %v", got)
	}
	c := []float32{0, 1, 0}
	if got := Cosine(a, c); got > 0.001 {
		t.Fatalf("orthogonal vectors want ~0 got %v", got)
	}
	if got := Cosine(a, a[:2]); got != 0 {
		t.Fatalf("mismatched dims want 0 got %v", got)
	}
}
