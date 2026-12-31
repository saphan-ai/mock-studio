package cli

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/saphan-ai/mock-studio/mocks/openapi/internal/oas"
	"github.com/saphan-ai/mock-studio/mocks/openapi/internal/skillgen"
)

// skill writes the SKILL.md of a mock built from a document: the generated part from the document and the
// manifest, the hand-written parts kept. With --check it writes nothing and exits 1 when the file is not
// what the inputs now produce. With --digest it stamps the saphan.generated-digest field of an existing
// SKILL.md only when the file's generated lines equal the regeneration from --spec and --manifest: the
// stamp must refuse what a regenerate would refuse, so stamping after a person's edit cannot become the
// baseline the next regenerate drops.
func skill(args []string, stdout, stderr io.Writer) int {
	var specPath, manifestPath, out, root string
	var check, digest bool
	fs := flag.NewFlagSet("skill", flag.ContinueOnError)
	fs.StringVar(&specPath, "spec", "", "the OpenAPI 3.x document the mock serves (required)")
	fs.StringVar(&manifestPath, "manifest", "", "the manifest the mock serves, from `openapi-mock manifest` (required)")
	fs.StringVar(&out, "out", "", "the SKILL.md to write; its hand-written parts are kept (required)")
	fs.StringVar(&root, "root", "", "the repository root the commands in the skill are relative to; default: the nearest parent of the document holding spec/MOCK_ADAPTER_V1.md")
	fs.BoolVar(&check, "check", false, "write nothing; exit 1 when the file differs from what the inputs produce")
	fs.BoolVar(&digest, "digest", false, "stamp the saphan.generated-digest field of the existing skill only when its generated lines equal the regeneration from --spec and --manifest (one-time migration)")
	if !parse(fs, args, stderr) {
		return ExitRefused
	}
	if digest {
		if out == "" {
			return refuse(stderr, "skill --digest needs --out.")
		}
		if specPath == "" || manifestPath == "" {
			return refuse(stderr, "skill --digest needs --spec and --manifest as well as --out.")
		}
	} else if specPath == "" || manifestPath == "" || out == "" {
		return refuse(stderr, "skill needs --spec, --manifest and --out.")
	}

	var existing []byte
	if digest {
		// stamping an existing file: it must be there
		var err error
		existing, err = os.ReadFile(out)
		if err != nil {
			return refuse(stderr, "the skill cannot be read: %v", err)
		}
	} else {
		var err error
		existing, err = os.ReadFile(out)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return refuse(stderr, "the skill cannot be read: %v", err)
		}
	}

	doc, manifestJSON, specRel, moduleRel, err := skillInputs(specPath, manifestPath, root)
	if err != nil {
		return refuse(stderr, "%v", err)
	}

	if digest {
		stamped, err := skillgen.DigestStamp(existing, skillgen.Input{
			Doc: doc, ManifestJSON: manifestJSON, SpecRel: specRel, ModuleRel: moduleRel, Existing: existing,
		})
		if err != nil {
			return refuse(stderr, "the skill %s was not stamped: %v", out, err)
		}
		if bytes.Equal(existing, stamped) {
			_, _ = fmt.Fprintf(stdout, "openapi-mock: %s is already stamped\n", out)
			return ExitOK
		}
		if err := os.WriteFile(out, stamped, 0o644); err != nil {
			_, _ = fmt.Fprintf(stderr, "openapi-mock: the skill cannot be written: %v\n", err)
			return ExitFailed
		}
		_, _ = fmt.Fprintf(stdout, "openapi-mock: stamped %s\n", out)
		return ExitOK
	}

	generated, err := skillgen.Generate(skillgen.Input{
		Doc: doc, ManifestJSON: manifestJSON, SpecRel: specRel, ModuleRel: moduleRel, Existing: existing,
	})
	if err != nil {
		return refuse(stderr, "the skill %s was not generated: %v", out, err)
	}
	same := bytes.Equal(existing, generated)
	switch {
	case check && !same:
		_, _ = fmt.Fprintf(stderr, "openapi-mock: %s is not what the document and the manifest produce, so it is stale; run `openapi-mock skill` without --check to regenerate it.\n", out)
		return ExitFailed
	case check || same:
		_, _ = fmt.Fprintf(stdout, "openapi-mock: %s is current\n", out)
		return ExitOK
	}
	if err := os.WriteFile(out, generated, 0o644); err != nil {
		_, _ = fmt.Fprintf(stderr, "openapi-mock: the skill cannot be written: %v\n", err)
		return ExitFailed
	}
	_, _ = fmt.Fprintf(stdout, "openapi-mock: wrote %s\n", out)
	return ExitOK
}

// skillInputs loads the document and the manifest and resolves the paths the generated skill embeds,
// the same way for every mode of `skill`.
func skillInputs(specPath, manifestPath, root string) (*oas.Document, []byte, string, string, error) {
	doc, err := oas.Load(specPath)
	if err != nil {
		return nil, nil, "", "", err
	}
	manifestJSON, err := os.ReadFile(manifestPath)
	if err != nil {
		return nil, nil, "", "", err
	}
	absSpec, err := filepath.Abs(specPath)
	if err != nil {
		return nil, nil, "", "", err
	}
	module, err := upwardWith(filepath.Dir(absSpec), "go.mod")
	if err != nil {
		return nil, nil, "", "", fmt.Errorf("the document is in no Go module (no go.mod above it), so the commands in the skill cannot name the module: %v", err)
	}
	if root == "" {
		if root, err = upwardWith(filepath.Dir(absSpec), filepath.Join("spec", "MOCK_ADAPTER_V1.md")); err != nil {
			return nil, nil, "", "", fmt.Errorf("no parent of the document holds spec/MOCK_ADAPTER_V1.md; pass --root: %v", err)
		}
	}
	moduleRel, err := filepath.Rel(root, module)
	if err != nil {
		return nil, nil, "", "", err
	}
	specRel, err := filepath.Rel(module, absSpec)
	if err != nil {
		return nil, nil, "", "", err
	}
	return doc, manifestJSON, filepath.ToSlash(specRel), filepath.ToSlash(moduleRel), nil
}

// upwardWith returns the nearest directory at or above dir that holds the named file.
func upwardWith(dir, name string) (string, error) {
	for d := dir; ; d = filepath.Dir(d) {
		if _, err := os.Stat(filepath.Join(d, name)); err == nil {
			return d, nil
		}
		if filepath.Dir(d) == d {
			return "", fmt.Errorf("no %s at or above %s", name, dir)
		}
	}
}
