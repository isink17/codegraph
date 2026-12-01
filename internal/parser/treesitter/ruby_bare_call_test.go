//go:build cgo

package treesitter

import (
	"context"
	"strings"
	"testing"

	"github.com/isink17/codegraph/internal/graph"
)

// Every `helper` occurrence is marked with what Ruby makes of it and what the
// adapter emits: `call` is a method call with an edge; `local` is a local
// variable read; `withheld` is a call in Ruby that the adapter does not emit,
// because the name is a local somewhere else in the same method; `none` has no
// edge for another reason (no call, no modelled source method, or a receiver
// that is not provably self).
const rubyBareCallSource = `class Widget
  attr_reader :name

  def helper
    1
  end

  def bare_call
    helper # call
  end

  def local_variable
    helper = 1
    helper # local
  end

  def parameter(helper)
    helper # local
  end

  def assign_after_use
    helper # withheld
    helper = 2
    helper # local
  end

  def self_assignment
    helper = helper # local
  end

  def conditional_assignment
    helper = 1 if false
    helper # local
  end

  def block_param
    [1].each { |helper| helper } # local
    helper # withheld
  end

  def block_local_assignment
    [1].each { helper = 1 }
    helper # withheld
  end

  def block_sees_outer_call
    [1].each { helper } # call
  end

  def keyword_param(helper:)
    helper # local
  end

  def optional_param(other = helper) # call
    other
  end

  def splat_param(*helper)
    helper # local
  end

  def block_arg(&helper)
    helper # local
  end

  def multiple_assignment
    helper, other = 1, 2
    helper # local
  end

  def nested_destructuring
    (other, helper), more = [1, 2], 3
    helper # local
  end

  def operator_assignment
    helper ||= 1
    helper # local
  end

  def rescue_variable
    begin
      raise "x"
    rescue => helper
    end
    helper # local
  end

  def for_variable
    for helper in [1]
    end
    helper # local
  end

  def named_capture
    /(?<helper>\w+)/ =~ "x"
    helper # local
  end

  def quoted_capture(s)
    /(?'helper'\d+)/ =~ s
    helper # local
  end

  def unicode_capture(s)
    /(?<名前>\d+)/ =~ s
    名前 # local
  end

  def percent_regex_capture(s)
    %r{(?'helper'a)} =~ s
    helper # local
  end

  def lookbehind_is_not_a_capture(s)
    /(?<=a)(?<!b)x/ =~ s
    helper # call
  end

  def string_key_pattern(value)
    case value
    in {"helper":}
    end
    helper # local
  end

  def single_quoted_key_pattern(value)
    case value
    in {'helper':}
    end
    helper # local
  end

  def nested_string_key_pattern(value)
    case value
    in [{"helper":}]
    end
    helper # local
  end

  def rightward_string_key(value)
    value => {"helper":}
    helper # local
  end

  def boolean_pattern_with_value(value)
    value in {"helper": Integer}
    helper # withheld
  end

  def lambda_param
    ->(helper) { helper } # local
  end

  def block_local_declaration
    [1].each { |x; helper| helper = x }
    helper # withheld
  end

  def array_pattern(value)
    case value
    in [helper]
      helper # local
    end
  end

  def hash_pattern(value)
    case value
    in {helper:}
      helper # local
    end
  end

  def rightward_pattern(value)
    value => helper
    helper # local
  end

  def implicit_block_parameter
    [1].each { it } # none
  end

  def defined_check
    defined?(helper) # none
  end

  def eval_does_not_declare
    eval("helper = 1")
    helper # call
  end

  def nested_scope_assignment
    class << helper = Object.new
    end
    helper # local
  end

  def nested_def_does_not_read
    def inner
      helper # none
    end
  end

  def endless = helper # call

  def paren_call
    helper() # call
  end

  def self_call
    self.helper # call
  end

  def bare_in_expression
    helper + 1 # call
  end

  def bare_as_argument
    puts helper # call
  end

  def bare_as_receiver
    helper.to_s # call
  end

  def bare_in_interpolation
    "#{helper}" # call
  end

  def bare_in_condition
    return 1 if helper # call
  end

  def self.singleton
    helper # call
  end

  def rebinding_block(other)
    other.instance_eval { helper } # none
  end

  def attribute
    name # call
  end
end

helper # none
`

func TestRubyBareIdentifierCallsFollowLocalVariableRule(t *testing.T) {
	pf, err := NewRuby().Parse(context.Background(), "widget.rb", []byte(rubyBareCallSource))
	if err != nil {
		t.Fatal(err)
	}
	watched := map[string]bool{"helper": true, "self.helper": true, "name": true, "it": true, "名前": true}
	edges := map[int]string{}
	for _, e := range pf.Edges {
		if watched[e.DstName] {
			edges[e.Line] = e.Evidence
		}
	}
	refs := map[int]bool{}
	for _, r := range pf.References {
		if r.Kind == "call" && watched[r.Name] {
			refs[r.Range.StartLine] = true
		}
	}
	checked := 0
	for i, line := range strings.Split(rubyBareCallSource, "\n") {
		_, marker, ok := strings.Cut(line, "# ")
		if !ok {
			continue
		}
		lineNo := i + 1
		want := marker == "call"
		evidence, got := edges[lineNo]
		if got != want || refs[lineNo] != want {
			t.Errorf("line %d %q (%s): edge=%v ref=%v, want %v", lineNo, strings.TrimSpace(line), marker, got, refs[lineNo], want)
		}
		if got && !strings.Contains(line, "self.") && evidence != "ruby:implicit_receiver" {
			t.Errorf("line %d: evidence %q, want ruby:implicit_receiver", lineNo, evidence)
		}
		checked++
	}
	if checked < 40 {
		t.Fatalf("only %d marked lines checked", checked)
	}
}

func TestRubyBareIdentifierCallsRespectNestedLexicalScopes(t *testing.T) {
	const src = `def outer
	def inner(helper)
		helper = 1
  end
  helper
  class << receiver = Object.new
    body_local = 1
  end
  receiver
end
`
	p, err := NewRuby().Parse(context.Background(), "nested.rb", []byte(src))
	if err != nil {
		t.Fatal(err)
	}
	if !hasRubyCallAtLine(p, "helper", 5) {
		t.Fatalf("nested method local suppressed outer helper call: %+v", p.Edges)
	}
	if hasRubyCallAtLine(p, "helper", 3) || hasRubyReferenceAtLine(p, "helper", 3) {
		t.Fatalf("nested helper local emitted as call/reference: edges=%+v refs=%+v", p.Edges, p.References)
	}
	if hasRubyCallAtLine(p, "receiver", 9) {
		t.Fatalf("singleton-class receiver assignment failed to declare outer local: %+v", p.Edges)
	}
}

func TestRubyBareIdentifierCallsDoNotTreatSingletonClassBodyAssignmentAsOuterLocal(t *testing.T) {
	const src = `def outer
  class << self
    helper = 1
  end
  helper
end
`
	p, err := NewRuby().Parse(context.Background(), "body.rb", []byte(src))
	if err != nil {
		t.Fatal(err)
	}
	if !hasRubyCallAtLine(p, "helper", 5) {
		t.Fatalf("singleton-class body assignment leaked into outer scope: %+v", p.Edges)
	}
}

func TestRubyBareIdentifierCallsDoNotLeakNestedCaptureOrPatternBindings(t *testing.T) {
	const src = `def outer
  def inner_capture
    /(?<helper>\w+)/ =~ "x"
  end
  def inner_pattern(value)
    value in {"helper":}
  end
  helper
end
`
	p, err := NewRuby().Parse(context.Background(), "bindings.rb", []byte(src))
	if err != nil {
		t.Fatal(err)
	}
	if !hasRubyCallAtLine(p, "helper", 8) {
		t.Fatalf("nested capture or pattern binding suppressed outer call: %+v", p.Edges)
	}
}

func TestRubyBareIdentifierCallsRecognizeSingletonMethodReceiverAssignment(t *testing.T) {
	const src = `def outer
  def (receiver = Object.new).run
  end
  receiver
end
`
	p, err := NewRuby().Parse(context.Background(), "singleton_method.rb", []byte(src))
	if err != nil {
		t.Fatal(err)
	}
	if hasRubyCallAtLine(p, "receiver", 4) {
		t.Fatalf("singleton-method receiver assignment did not declare outer local: %+v", p.Edges)
	}
}

func TestRubyBareIdentifierCallsKeepSingletonMethodOwnerScope(t *testing.T) {
	const src = `class Widget
  def self.outer
    class << (helper = Object.new)
    end
    helper
  end
end
`
	p, err := NewRuby().Parse(context.Background(), "singleton_owner.rb", []byte(src))
	if err != nil {
		t.Fatal(err)
	}
	if hasRubyCallAtLine(p, "helper", 5) || hasRubyReferenceAtLine(p, "helper", 5) {
		t.Fatalf("singleton-method owner lost receiver binding: edges=%+v refs=%+v", p.Edges, p.References)
	}
}

func TestRubyBareIdentifierCallsKeepReceiverExpressionBindingsInOuterScope(t *testing.T) {
	const src = `def outer
  class << (/(?<helper>x)/ =~ "x"; Object.new)
  end
  helper
end
`
	p, err := NewRuby().Parse(context.Background(), "receiver_bindings.rb", []byte(src))
	if err != nil {
		t.Fatal(err)
	}
	if hasRubyCallAtLine(p, "helper", 4) || hasRubyReferenceAtLine(p, "helper", 4) {
		t.Fatalf("receiver-expression capture was not owned by outer scope: edges=%+v refs=%+v", p.Edges, p.References)
	}
}

func TestRubyBareIdentifierCallsKeepNestedReceiverEvaluationWithOuterScope(t *testing.T) {
	const src = `def outer
  def (begin
    def (helper = Object.new).inner
    end
    Object.new
  end).run
  end
  helper
end
`
	p, err := NewRuby().Parse(context.Background(), "nested_receiver.rb", []byte(src))
	if err != nil {
		t.Fatal(err)
	}
	if hasRubyCallAtLine(p, "helper", 8) || hasRubyReferenceAtLine(p, "helper", 8) {
		t.Fatalf("nested receiver assignment did not bind in outer scope: edges=%+v refs=%+v", p.Edges, p.References)
	}
}

func TestRubyBareIdentifierCallsRespectNestedSingletonClassBodyBoundary(t *testing.T) {
	const src = `def outer
  class << self
    class << (helper = Object.new)
    end
  end
  helper
end
`
	p, err := NewRuby().Parse(context.Background(), "nested_singleton_body.rb", []byte(src))
	if err != nil {
		t.Fatal(err)
	}
	if !hasRubyCallAtLine(p, "helper", 6) {
		t.Fatalf("nested singleton-class body binding leaked into outer method: %+v", p.Edges)
	}
}

func hasRubyCallAtLine(p graph.ParsedFile, name string, line int) bool {
	for _, e := range p.Edges {
		if e.Kind == "calls" && e.DstName == name && e.Line == line {
			return true
		}
	}
	return false
}

func hasRubyReferenceAtLine(p graph.ParsedFile, name string, line int) bool {
	for _, r := range p.References {
		if r.Kind == "call" && r.Name == name && r.Range.StartLine == line {
			return true
		}
	}
	return false
}

// `def !=(obj)` parses as an endless `def !` with body `(obj)`, and the rest of
// the file loses its nesting without an error node, so the parameter `obj` would
// read as a call.
func TestRubyBareIdentifierCallsSkipMisparsedFile(t *testing.T) {
	const src = `class Box
  def obj; end

  def !=(obj)
    return false if obj.equal?(self)
    obj
  end

  def other
    obj
  end
end
`
	pf, err := NewRuby().Parse(context.Background(), "box.rb", []byte(src))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range pf.Edges {
		if e.DstName == "obj" {
			t.Fatalf("bare identifier emitted from a misparsed file: %+v", e)
		}
	}
}

func TestRubyBareIdentifierCallsSkipFileWithSyntaxError(t *testing.T) {
	const src = `class Box
  def helper; end

  def run
    helper
  end

  def broken(
end
`
	pf, err := NewRuby().Parse(context.Background(), "box.rb", []byte(src))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range pf.Edges {
		if e.DstName == "helper" {
			t.Fatalf("bare identifier emitted from a file with a syntax error: %+v", e)
		}
	}
}
