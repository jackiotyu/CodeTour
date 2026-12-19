package chunk

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/codetour/codetour/internal/git"
	"github.com/codetour/codetour/internal/manifest"
)

func TestBuildManifestTypeScriptTSXAndGo(t *testing.T) {
	dir := t.TempDir()
	run := func(args ...string) {
		cmd := exec.Command(args[0], args[1:]...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Test",
			"GIT_AUTHOR_EMAIL=test@example.com",
			"GIT_COMMITTER_NAME=Test",
			"GIT_COMMITTER_EMAIL=test@example.com",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("command %v failed: %v\n%s", args, err, string(out))
		}
	}
	write := func(rel, content string) {
		full := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	run("git", "init", "-b", "main")
	write("src/session.ts", `import { token } from "./token";

export interface User {
  id: string;
}

export type SessionID = string;

export function oldHelper() {
  return "old";
}

export function createSession(user: User): SessionID {
  const prefix = "s_";
  const a = 1;
  const b = 2;
  const c = 3;
  const d = 4;
  const e = 5;
  const f = 6;
  const g = 7;
  const h = 8;
  return token(prefix + user.id + a + b + c + d + e + f + g + h);
}

export class SessionStore {
  get(id: string): string | undefined {
    return id;
  }
}
`)
	write("src/Badge.tsx", `import React from "react";

export const Badge = ({ label }: { label: string }) => {
  return <span>{label}</span>;
};
`)
	write("pkg/service.go", `package service

import "fmt"

type Store interface {
	Get(id string) string
}

type Service struct {
	store Store
}

func FormatID(id string) string {
	return id
}

func (s *Service) Handle(id string) string {
	step1 := id
	step2 := step1
	step3 := step2
	step4 := step3
	step5 := step4
	step6 := step5
	step7 := step6
	step8 := step7
	return fmt.Sprintf("ok:%s", step8)
}
`)
	write("pkg/deleted.go", `package service

func RemovedFileFunc() {}
`)
	run("git", "add", ".")
	run("git", "commit", "-m", "init")

	// Modify TS: import, added interface, modified interface, modified type, deleted function,
	// added function, multi-hunk same function, class method.
	write("src/session.ts", `import { token, sign } from "./token";

export interface AuthConfig {
  issuer: string;
}

export interface User {
  id: string;
  roles: string[];
}

export type SessionID = "v2_" | string;

export function newHelper(id: string): string {
  return id.toUpperCase();
}

export function createSession(user: User): SessionID {
  const prefix = "v2_";
  const a = 1;
  const b = 2;
  const c = 3;
  const d = 4;
  const e = 5;
  const f = 6;
  const g = 7;
  const h = 8;
  return sign(token(prefix + user.id + a + b + c + d + e + f + g + h));
}

export class SessionStore {
  get(id: string): string | undefined {
    return id.trim();
  }
}
`)
	// Modify TSX component
	write("src/Badge.tsx", `import React from "react";

export const Badge = ({ label }: { label: string }) => {
  return <span className="pill">{label}</span>;
};
`)
	// Modify Go: import, interface, struct, modified function, multi-hunk method, add new function.
	write("pkg/service.go", `package service

import (
	"fmt"
	"strings"
)

type Store interface {
	Get(id string) string
	Set(id, val string)
}

type Service struct {
	store  Store
	prefix string
}

func FormatID(id string) string {
	return strings.TrimSpace(id)
}

func (s *Service) Handle(id string) string {
	step1 := strings.TrimSpace(id)
	step2 := step1
	step3 := step2
	step4 := step3
	step5 := step4
	step6 := step5
	step7 := step6
	step8 := step7
	return fmt.Sprintf("%s:%s", s.prefix, step8)
}

func NewService(s Store) *Service {
	return &Service{store: s}
}
`)
	// Delete Go file
	if err := os.Remove(filepath.Join(dir, "pkg/deleted.go")); err != nil {
		t.Fatal(err)
	}
	// Broken Go syntax -> fallback
	write("pkg/broken.go", "package service\nfunc broken( {\n")
	// Broken TS syntax -> fallback
	write("src/broken.ts", "export function broken( {\n  return 1;\n")
	// Unsupported language -> fallback
	write("README.md", "# Updated docs\n")

	res, err := git.CollectChanges(dir, git.Options{Scope: git.ScopeWorktree})
	if err != nil {
		t.Fatalf("CollectChanges error: %v", err)
	}

	m := BuildManifest(res)

	find := func(path, kind, symbol string) *manifest.Chunk {
		for i := range m.Chunks {
			c := &m.Chunks[i]
			if c.Path == path && c.Kind == kind && (symbol == "" || c.Symbol == symbol) {
				return c
			}
		}
		return nil
	}

	// TS checks
	if c := find("src/session.ts", "function", "newHelper"); c == nil || c.MappingStatus != manifest.MappingExact {
		t.Errorf("expected exact added function chunk newHelper; chunks=%+v", m.Chunks)
	}
	if c := find("src/session.ts", "function", "createSession"); c == nil || c.MappingStatus != manifest.MappingExact {
		t.Errorf("expected exact chunk for createSession; chunks=%+v", m.Chunks)
	} else if len(c.DiffHunks) != 2 {
		t.Errorf("expected 2 merged hunks inside createSession, got %d", len(c.DiffHunks))
	}
	if c := find("src/session.ts", "function", "oldHelper"); c == nil {
		t.Errorf("expected deleted function chunk oldHelper; chunks=%+v", m.Chunks)
	} else if c.ChangeType != "deleted" || c.MappingStatus != manifest.MappingUnavailable || c.Location.New != nil || c.Location.Old == nil {
		t.Errorf("deleted function oldHelper should be unavailable with Old only: %+v", c)
	}
	if c := find("src/session.ts", "method", "SessionStore.get"); c == nil || c.MappingStatus != manifest.MappingExact {
		t.Errorf("expected exact method chunk SessionStore.get")
	}
	if c := find("src/session.ts", "interface", "AuthConfig"); c == nil || c.MappingStatus != manifest.MappingExact {
		t.Errorf("expected exact added interface chunk AuthConfig")
	}
	if c := find("src/session.ts", "interface", "User"); c == nil || c.MappingStatus != manifest.MappingExact {
		t.Errorf("expected exact interface chunk User")
	}
	if c := find("src/session.ts", "type", "SessionID"); c == nil || c.MappingStatus != manifest.MappingExact {
		t.Errorf("expected exact type chunk SessionID")
	}
	if c := find("src/session.ts", "import", "imports"); c == nil || c.MappingStatus != manifest.MappingExact {
		t.Errorf("expected exact import chunk for session.ts")
	}
	// TSX check
	if c := find("src/Badge.tsx", "function", "Badge"); c == nil || c.MappingStatus != manifest.MappingExact {
		t.Errorf("expected exact TSX component chunk Badge")
	}
	// Go checks
	if c := find("pkg/service.go", "function", "NewService"); c == nil || c.MappingStatus != manifest.MappingExact {
		t.Errorf("expected exact Go added function chunk NewService")
	}
	if c := find("pkg/service.go", "function", "FormatID"); c == nil || c.MappingStatus != manifest.MappingExact {
		t.Errorf("expected exact Go modified function chunk FormatID")
	}
	if c := find("pkg/service.go", "method", "Service.Handle"); c == nil || c.MappingStatus != manifest.MappingExact {
		t.Errorf("expected exact Go method chunk Service.Handle")
	} else if len(c.DiffHunks) != 2 {
		t.Errorf("expected 2 merged hunks inside Service.Handle, got %d", len(c.DiffHunks))
	}
	if c := find("pkg/service.go", "interface", "Store"); c == nil || c.MappingStatus != manifest.MappingExact {
		t.Errorf("expected exact Go interface chunk Store")
	}
	if c := find("pkg/service.go", "type", "Service"); c == nil || c.MappingStatus != manifest.MappingExact {
		t.Errorf("expected exact Go struct/type chunk Service")
	}
	if c := find("pkg/service.go", "import", "imports"); c == nil || c.MappingStatus != manifest.MappingExact {
		t.Errorf("expected exact Go import chunk")
	}
	// No spurious blank-line fallback chunks in cleanly parsed files
	for _, path := range []string{"pkg/service.go", "src/session.ts"} {
		for _, c := range m.Chunks {
			if c.Path == path && c.Kind == "hunk" && c.MappingStatus == manifest.MappingFallback {
				t.Errorf("unexpected fallback hunk chunk in %s: %+v", path, c)
			}
		}
	}
	// Deleted file check: Location.New must be nil and MappingStatus unavailable
	if c := find("pkg/deleted.go", "function", "RemovedFileFunc"); c == nil {
		t.Errorf("expected deleted file chunk for RemovedFileFunc")
	} else if c.Location.New != nil || c.MappingStatus != manifest.MappingUnavailable || c.Location.Old == nil {
		t.Errorf("deleted chunk should keep Old, nil New, unavailable status: %+v", c)
	}
	// Broken AST fallback checks
	if c := find("pkg/broken.go", "hunk", ""); c == nil || c.MappingStatus != manifest.MappingFallback {
		t.Errorf("expected fallback hunk chunk for broken.go; chunks=%+v", m.Chunks)
	}
	if c := find("src/broken.ts", "hunk", ""); c == nil || c.MappingStatus != manifest.MappingFallback {
		t.Errorf("expected fallback hunk chunk for broken.ts; chunks=%+v", m.Chunks)
	}
	// Unsupported language preserved
	if c := find("README.md", "hunk", ""); c == nil || c.MappingStatus != manifest.MappingFallback {
		t.Errorf("expected fallback hunk chunk for README.md")
	}
	if m.Stats.UnsupportedFiles != 1 {
		t.Errorf("expected UnsupportedFiles=1, got %d", m.Stats.UnsupportedFiles)
	}
}
