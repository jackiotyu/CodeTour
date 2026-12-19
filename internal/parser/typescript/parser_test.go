package typescript

import (
	"testing"

	"github.com/codetour/codetour/internal/parser"
)

func TestParseTypeScriptNodes(t *testing.T) {
	src := `import { token } from "./token";

export interface User {
  id: string;
  roles: string[];
}

export type SessionID = string;

export const DEFAULT_TTL = 3600;

export function createSession(user: User): SessionID {
  return token(user.id);
}

export class SessionStore {
  private map = new Map<string, User>();

  get(id: string): User | undefined {
    return this.map.get(id);
  }
}

export { DEFAULT_TTL };
`
	res := Parse([]byte(src), false)
	if res.HasError {
		t.Fatalf("unexpected parse error: %s ranges=%v", res.ErrorMsg, res.ErrorRanges)
	}

	want := map[string]parser.NodeKind{
		"imports":          parser.KindImport,
		"User":             parser.KindInterface,
		"SessionID":        parser.KindType,
		"DEFAULT_TTL":      parser.KindVariable,
		"createSession":    parser.KindFunction,
		"SessionStore":     parser.KindClass,
		"SessionStore.get": parser.KindMethod,
		"exports":          parser.KindModule,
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

func TestParseTSXComponent(t *testing.T) {
	src := `import React from "react";

interface Props {
  name: string;
}

export const Greeting = ({ name }: Props) => {
  return <div className="greeting">Hello, {name}</div>;
};
`
	res := Parse([]byte(src), true)
	if res.HasError {
		t.Fatalf("unexpected TSX parse error: %s", res.ErrorMsg)
	}
	found := false
	for _, n := range res.Nodes {
		if n.Symbol == "Greeting" && n.Kind == parser.KindFunction {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("expected TSX component Greeting as function node, got %+v", res.Nodes)
	}
}

func TestParseTypeScriptSyntaxError(t *testing.T) {
	src := `export function broken( {
  return 1;
`
	res := Parse([]byte(src), false)
	if !res.HasError || len(res.ErrorRanges) == 0 {
		t.Fatalf("expected HasError=true and non-empty ErrorRanges, got %+v", res)
	}
}
