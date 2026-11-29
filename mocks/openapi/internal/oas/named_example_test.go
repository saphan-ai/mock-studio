package oas

import (
	"strings"
	"testing"
)

const namedExamples = `
openapi: 3.1.0
info: {title: Named, version: "1"}
paths:
  /list:
    get:
      operationId: list
      responses:
        "200":
          description: ok
          content:
            application/json:
              examples:
                a: {value: [1, 2, 3]}
                b: {value: []}
`

// The answer of a chosen named example is built once per operation and key, not on every call.
func TestSuccessAnswerWithIsBuiltOncePerOperationAndKey(t *testing.T) {
	o := op(t, loadText(t, namedExamples), "list")
	a, b := o.SuccessAnswerWith("a"), o.SuccessAnswerWith("a")
	if len(a.Body) == 0 || &a.Body[0] != &b.Body[0] {
		t.Fatal("two calls with one example key built two answers; the answer is not computed once")
	}
	if a.Example != "a" || string(a.Body) != "[1,2,3]" {
		t.Fatalf("answer = %q from %q, want [1,2,3] from a", a.Body, a.Example)
	}
	if c := o.SuccessAnswerWith("b"); c.Example != "b" || string(c.Body) != "[]" {
		t.Fatalf("a second key answers %q from %q, want [] from b", c.Body, c.Example)
	}
	if d := o.SuccessAnswerWith("nope"); d.Example != o.SuccessAnswer().Example {
		t.Fatalf("an unknown key answered from %q, want the default's", d.Example)
	}
}

// A named example whose $ref does not resolve refuses the document at start, even when it is not the first and even
// when an example sits beside the examples map.
func TestLoadRefusesAnUnresolvedRefInAnyNamedExample(t *testing.T) {
	doc := `
openapi: 3.1.0
info: {title: Broken, version: "1"}
paths:
  /list:
    get:
      operationId: list
      responses:
        "200":
          description: ok
          content:
            application/json:
              example: [1]
              examples:
                a: {value: [1]}
                z: {$ref: "#/components/examples/missing"}
`
	_, err := Load(writeDoc(t, doc))
	if err == nil {
		t.Fatal("a named example with an unresolved $ref loaded")
	}
	if !strings.Contains(err.Error(), "examples/z") {
		t.Fatalf("the refusal does not locate the example: %v", err)
	}
}

// With no setting the mock answers with the author's first example, the one first in the document, and keeps the
// document's order for the rest, whatever the names sort like. YAML and JSON alike.
func TestNamedExamplesKeepTheDocumentOrder(t *testing.T) {
	yamlDoc := `
openapi: 3.1.0
info: {title: Order, version: "1"}
paths:
  /list:
    get:
      operationId: list
      responses:
        "200":
          description: ok
          content:
            application/json:
              examples:
                normal: {value: [1, 2, 3]}
                empty: {value: []}
                duplicate: {value: [1, 2, 1]}
`
	jsonDoc := `{"openapi":"3.1.0","info":{"title":"Order","version":"1"},"paths":{"/list":{"get":{"operationId":"list",
"responses":{"200":{"description":"ok","content":{"application/json":{"examples":{
"normal":{"value":[1,2,3]},"empty":{"value":[]},"duplicate":{"value":[1,2,1]}}}}}}}}}}`
	for name, text := range map[string]string{"yaml": yamlDoc, "json": jsonDoc} {
		t.Run(name, func(t *testing.T) {
			o := op(t, loadText(t, text), "list")
			if got := o.SuccessAnswer(); got.Example != "normal" || string(got.Body) != "[1,2,3]" {
				t.Fatalf("the default answers %q from %q, want [1,2,3] from normal", got.Body, got.Example)
			}
			if got := strings.Join(o.ExampleKeys(), ","); got != "normal,empty,duplicate" {
				t.Fatalf("example keys = %s, want the document's order normal,empty,duplicate", got)
			}
			if got := o.SuccessAnswerWith("duplicate"); string(got.Body) != "[1,2,1]" {
				t.Fatalf("a chosen example answers %q, want [1,2,1]", got.Body)
			}
		})
	}
}

// A key the operation does not carry stores nothing: what is kept stays bounded by the document.
func TestSuccessAnswerWithAnUnknownKeyKeepsNothing(t *testing.T) {
	o := op(t, loadText(t, namedExamples), "list")
	kept := func() int {
		n := 0
		o.named.Range(func(_, _ any) bool { n++; return true })
		return n
	}
	for _, key := range []string{"nope", "A", "a ", "c", "never-in-the-document"} {
		o.SuccessAnswerWith(key)
	}
	if n := kept(); n != 0 {
		t.Fatalf("unknown keys left %d entries kept, want 0", n)
	}
	o.SuccessAnswerWith("a")
	o.SuccessAnswerWith("b")
	if n := kept(); n != 2 {
		t.Fatalf("two document keys left %d entries kept, want 2", n)
	}
}
