package golang

import (
	"testing"

	"github.com/codetour/codetour/internal/parser"
)

func TestParseGoNodes(t *testing.T) {
	src := `package auth

import (
	"context"
	"fmt"
)

// Store persists sessions.
type Store interface {
	Get(ctx context.Context, id string) (string, error)
}

type Service struct {
	store Store
}

var defaultTTL = 60

// Create creates a session.
func Create(name string) string {
	return fmt.Sprintf("s:%s", name)
}

func (s *Service) Lookup(id string) string {
	return id
}
`
	res := Parse("auth.go", []byte(src))
	if res.HasError {
		t.Fatalf("unexpected parse error: %s", res.ErrorMsg)
	}

	want := map[string]parser.NodeKind{
		"package auth":   parser.KindModule,
		"imports":        parser.KindImport,
		"Store":          parser.KindInterface,
		"Service":        parser.KindType,
		"defaultTTL":     parser.KindVariable,
		"Create":         parser.KindFunction,
		"Service.Lookup": parser.KindMethod,
	}

	got := map[string]parser.NodeKind{}
	for _, n := range res.Nodes {
		got[n.Symbol] = n.Kind
	}

	for sym, kind := range want {
		if got[sym] != kind {
			t.Errorf("symbol %q: got kind %q, want %q (all: %+v)", sym, got[sym], kind, res.Nodes)
		}
	}
}

func TestParseGoSyntaxError(t *testing.T) {
	src := `package broken
func oops( {
`
	res := Parse("broken.go", []byte(src))
	if !res.HasError {
		t.Fatal("expected HasError=true for invalid Go syntax")
	}
}
