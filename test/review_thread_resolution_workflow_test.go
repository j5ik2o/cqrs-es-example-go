package test_test

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

type workflowDoc struct {
	On   map[string]yaml.Node `yaml:"on"`
	Jobs struct {
		Refresh struct {
			If          string            `yaml:"if"`
			Uses        string            `yaml:"uses"`
			Permissions map[string]string `yaml:"permissions"`
			With        map[string]string `yaml:"with"`
		} `yaml:"refresh"`
	} `yaml:"jobs"`
}

type triggerSpec struct {
	Branches []string `yaml:"branches"`
	Types    []string `yaml:"types"`
}

type eventOutcome string

const (
	outcomeEvaluated eventOutcome = "evaluated"
	outcomeSkipped   eventOutcome = "skipped"
	outcomeNoRun     eventOutcome = "no run"
)

type prEventCase struct {
	name     string
	event    string
	payload  map[string]any
	expected []eventOutcome
}

const beforeWorkflow = `name: Review Thread Resolution

on:
  pull_request_review:
    types: [submitted, edited, dismissed]
  pull_request_review_comment:
    types: [created, edited, deleted]
  issue_comment:
    types: [created, edited, deleted]
  schedule:
    - cron: "17 18 * * *"
  workflow_dispatch:
    inputs:
      pr_number:
        description: PR number to refresh. Leave empty to refresh all open main PRs.
        required: false
        type: string
      wait_for_other_checks:
        description: Wait for other PR checks before evaluating review threads.
        required: false
        default: true
        type: boolean

jobs:
  refresh:
    uses: j5ik2o/ci/.github/workflows/review-thread-resolution.yml@v1
    permissions:
      contents: read
      checks: write
      statuses: write
      issues: read
      pull-requests: read
    with:
      pr_number: ${{ inputs.pr_number }}
      wait_for_other_checks: ${{ inputs.wait_for_other_checks }}
      base_branch: main
      required_context: Check unresolved comments
      skip_status_for_dependabot: "false"
      ci_ref: v1
`

const skipBotNoBodyIf = "${{ github.event_name != 'pull_request_review' || github.event.action != 'submitted' || github.event.sender.type != 'Bot' || github.event.review.body != '' }}"

func workflowPath(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	require.True(t, ok)
	return filepath.Join(filepath.Dir(file), "..", ".github", "workflows", "review-thread-resolution.yml")
}

func parseWorkflow(t *testing.T, raw []byte) workflowDoc {
	t.Helper()
	var doc workflowDoc
	require.NoError(t, yaml.Unmarshal(raw, &doc))
	return doc
}

func decodeTrigger(t *testing.T, node yaml.Node) triggerSpec {
	t.Helper()
	var spec triggerSpec
	if node.Kind == yaml.MappingNode {
		require.NoError(t, node.Decode(&spec))
	}
	return spec
}

func eventSender(login string) map[string]any {
	senderType := "User"
	if strings.HasSuffix(login, "[bot]") {
		senderType = "Bot"
	}
	return map[string]any{"login": login, "type": senderType}
}

func prPayload(action, login string, changes map[string]any) map[string]any {
	payload := map[string]any{
		"action":       action,
		"sender":       eventSender(login),
		"pull_request": map[string]any{"number": 42},
	}
	if changes != nil {
		payload["changes"] = changes
	}
	return payload
}

func reviewPayload(action, login string, body any) map[string]any {
	return map[string]any{
		"action": action,
		"sender": eventSender(login),
		"review": map[string]any{"body": body},
	}
}

func commentPayload(action, login string) map[string]any {
	return map[string]any{
		"action": action,
		"sender": eventSender(login),
	}
}

func workflowEventCases() []prEventCase {
	const coderabbit = "coderabbitai[bot]"
	retarget := map[string]any{"base": map[string]any{"ref": map[string]any{"from": "feature"}}}
	bodyEdit := map[string]any{"body": map[string]any{"from": "old"}}
	titleEdit := map[string]any{"title": map[string]any{"from": "old"}}

	return []prEventCase{
		{name: "human push", event: "pull_request", payload: prPayload("synchronize", "j5ik2o", nil), expected: []eventOutcome{outcomeEvaluated}},
		{name: "bot push", event: "pull_request", payload: prPayload("synchronize", "dependabot[bot]", nil), expected: []eventOutcome{outcomeEvaluated}},
		{name: "PR opened", event: "pull_request", payload: prPayload("opened", "j5ik2o", nil), expected: []eventOutcome{outcomeEvaluated}},
		{name: "PR reopened", event: "pull_request", payload: prPayload("reopened", "j5ik2o", nil), expected: []eventOutcome{outcomeEvaluated}},
		{name: "PR base retargeted to main", event: "pull_request", payload: prPayload("edited", "j5ik2o", retarget), expected: []eventOutcome{outcomeEvaluated}},
		{name: "PR body edited", event: "pull_request", payload: prPayload("edited", coderabbit, bodyEdit), expected: []eventOutcome{outcomeSkipped, outcomeNoRun}},
		{name: "PR title edited", event: "pull_request", payload: prPayload("edited", "j5ik2o", titleEdit), expected: []eventOutcome{outcomeSkipped, outcomeNoRun}},
		{name: "bot review with body", event: "pull_request_review", payload: reviewPayload("submitted", coderabbit, "Actionable comments posted: 2"), expected: []eventOutcome{outcomeEvaluated}},
		{name: "bot review with nil body", event: "pull_request_review", payload: reviewPayload("submitted", coderabbit, nil), expected: []eventOutcome{outcomeEvaluated}},
		{name: "bot review with empty body", event: "pull_request_review", payload: reviewPayload("submitted", coderabbit, ""), expected: []eventOutcome{outcomeEvaluated}},
		{name: "bot review edited", event: "pull_request_review", payload: reviewPayload("edited", coderabbit, "Actionable comments posted: 2"), expected: []eventOutcome{outcomeEvaluated}},
		{name: "review dismissed", event: "pull_request_review", payload: reviewPayload("dismissed", coderabbit, nil), expected: []eventOutcome{outcomeEvaluated}},
		{name: "review comment created", event: "pull_request_review_comment", payload: commentPayload("created", coderabbit), expected: []eventOutcome{outcomeNoRun}},
		{name: "issue comment created", event: "issue_comment", payload: commentPayload("created", "j5ik2o"), expected: []eventOutcome{outcomeNoRun}},
		{name: "issue comment edited", event: "issue_comment", payload: commentPayload("edited", coderabbit), expected: []eventOutcome{outcomeNoRun}},
		{name: "scheduled refresh", event: "schedule", payload: map[string]any{}, expected: []eventOutcome{outcomeEvaluated}},
		{name: "manual dispatch", event: "workflow_dispatch", payload: map[string]any{}, expected: []eventOutcome{outcomeEvaluated}},
	}
}

func evaluateOutcome(t *testing.T, doc workflowDoc, tc prEventCase) eventOutcome {
	t.Helper()
	node, exists := doc.On[tc.event]
	if !exists {
		return outcomeNoRun
	}
	spec := decodeTrigger(t, node)
	if action, ok := tc.payload["action"].(string); ok && len(spec.Types) > 0 {
		if !slices.Contains(spec.Types, action) {
			return outcomeNoRun
		}
	}
	if strings.TrimSpace(doc.Jobs.Refresh.If) == "" {
		return outcomeEvaluated
	}
	ctx := map[string]any{
		"github": map[string]any{
			"event_name": tc.event,
			"event":      tc.payload,
		},
		"inputs": map[string]any{},
	}
	if isTruthy(evalActionsExpr(t, doc.Jobs.Refresh.If, ctx)) {
		return outcomeEvaluated
	}
	return outcomeSkipped
}

func findViolations(t *testing.T, doc workflowDoc) []string {
	t.Helper()
	var violations []string
	for _, tc := range workflowEventCases() {
		actual := evaluateOutcome(t, doc, tc)
		if !slices.Contains(tc.expected, actual) {
			violations = append(violations, fmt.Sprintf("%s: got %s, want %v", tc.name, actual, tc.expected))
		}
	}
	return violations
}

// Minimal GitHub Actions expression evaluator for job-level if conditions.
type exprParser struct {
	tokens []string
	pos    int
	ctx    map[string]any
}

func evalActionsExpr(t *testing.T, raw string, ctx map[string]any) any {
	t.Helper()
	expr := strings.TrimSpace(raw)
	if strings.HasPrefix(expr, "${{") && strings.HasSuffix(expr, "}}") {
		expr = strings.TrimSpace(expr[3 : len(expr)-2])
	}
	p := &exprParser{tokens: tokenizeExpr(t, expr), ctx: ctx}
	val := p.parseOr(t)
	require.Equal(t, len(p.tokens), p.pos, "unexpected trailing tokens in expression: %s", raw)
	return val
}

func tokenizeExpr(t *testing.T, s string) []string {
	t.Helper()
	var tokens []string
	for i := 0; i < len(s); {
		switch s[i] {
		case ' ', '\t', '\n', '\r':
			i++
		case '(', ')':
			tokens = append(tokens, s[i:i+1])
			i++
		case '\'':
			j := i + 1
			for j < len(s) && s[j] != '\'' {
				j++
			}
			require.Less(t, j, len(s), "unterminated string literal in %q", s)
			tokens = append(tokens, s[i:j+1])
			i = j + 1
		default:
			if i+1 < len(s) {
				two := s[i : i+2]
				if two == "||" || two == "&&" || two == "==" || two == "!=" {
					tokens = append(tokens, two)
					i += 2
					continue
				}
			}
			if s[i] == '!' {
				tokens = append(tokens, "!")
				i++
				continue
			}
			j := i
			for j < len(s) && isIdentChar(s[j]) {
				j++
			}
			require.Greater(t, j, i, "unexpected character %q in %q", s[i], s)
			tokens = append(tokens, s[i:j])
			i = j
		}
	}
	return tokens
}

func isIdentChar(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '_' || b == '.'
}

func (p *exprParser) peek() string {
	if p.pos >= len(p.tokens) {
		return ""
	}
	return p.tokens[p.pos]
}

func (p *exprParser) parseOr(t *testing.T) any {
	left := p.parseAnd(t)
	for p.peek() == "||" {
		p.pos++
		right := p.parseAnd(t)
		if !isTruthy(left) {
			left = right
		}
	}
	return left
}

func (p *exprParser) parseAnd(t *testing.T) any {
	left := p.parseEq(t)
	for p.peek() == "&&" {
		p.pos++
		right := p.parseEq(t)
		if isTruthy(left) {
			left = right
		}
	}
	return left
}

func (p *exprParser) parseEq(t *testing.T) any {
	left := p.parseUnary(t)
	for p.peek() == "==" || p.peek() == "!=" {
		op := p.peek()
		p.pos++
		right := p.parseUnary(t)
		eq := actionsEqual(left, right)
		if op == "==" {
			left = eq
		} else {
			left = !eq
		}
	}
	return left
}

func (p *exprParser) parseUnary(t *testing.T) any {
	if p.peek() == "!" {
		p.pos++
		return !isTruthy(p.parseUnary(t))
	}
	return p.parsePrimary(t)
}

func (p *exprParser) parsePrimary(t *testing.T) any {
	tok := p.peek()
	require.NotEmpty(t, tok, "unexpected end of expression")
	p.pos++
	if tok == "(" {
		val := p.parseOr(t)
		require.Equal(t, ")", p.peek(), "expected closing parenthesis")
		p.pos++
		return val
	}
	if strings.HasPrefix(tok, "'") && strings.HasSuffix(tok, "'") {
		return tok[1 : len(tok)-1]
	}
	switch tok {
	case "true":
		return true
	case "false":
		return false
	case "null":
		return nil
	default:
		return lookupPath(p.ctx, tok)
	}
}

func lookupPath(ctx map[string]any, path string) any {
	var cur any = ctx
	for _, part := range strings.Split(path, ".") {
		m, ok := cur.(map[string]any)
		if !ok {
			return nil
		}
		cur = m[part]
	}
	return cur
}

func isTruthy(v any) bool {
	switch val := v.(type) {
	case nil:
		return false
	case bool:
		return val
	case string:
		return val != ""
	default:
		return true
	}
}

func actionsEqual(a, b any) bool {
	// GitHub Actions coerces null to empty string when compared with a string.
	if a == nil {
		if s, ok := b.(string); ok {
			return s == ""
		}
	}
	if b == nil {
		if s, ok := a.(string); ok {
			return s == ""
		}
	}
	return a == b
}

func TestReviewThreadResolutionTriggers(t *testing.T) {
	raw, err := os.ReadFile(workflowPath(t))
	require.NoError(t, err)
	doc := parseWorkflow(t, raw)

	t.Run("runs only on PR events and preserves required context settings", func(t *testing.T) {
		require.NotContains(t, doc.On, "issue_comment")
		require.NotContains(t, doc.On, "pull_request_review_comment")
		require.Contains(t, doc.On, "pull_request")
		require.Contains(t, doc.On, "pull_request_review")
		require.Contains(t, doc.On, "schedule")
		require.Contains(t, doc.On, "workflow_dispatch")

		prTrigger := decodeTrigger(t, doc.On["pull_request"])
		require.Equal(t, []string{"main"}, prTrigger.Branches)
		require.Equal(t, []string{"opened", "synchronize", "reopened", "edited"}, prTrigger.Types)

		reviewTrigger := decodeTrigger(t, doc.On["pull_request_review"])
		require.Equal(t, []string{"submitted", "edited", "dismissed"}, reviewTrigger.Types)

		require.Equal(t, "j5ik2o/ci/.github/workflows/review-thread-resolution.yml@v1", doc.Jobs.Refresh.Uses)
		require.Equal(t, "Check unresolved comments", doc.Jobs.Refresh.With["required_context"])
		require.Equal(t, "v1", doc.Jobs.Refresh.With["ci_ref"])

		require.Empty(t, findViolations(t, doc))
	})

	t.Run("negative control: before fix, comments run on main and PR events get no run", func(t *testing.T) {
		before := parseWorkflow(t, []byte(beforeWorkflow))
		require.Equal(t, []string{
			"human push: got no run, want [evaluated]",
			"bot push: got no run, want [evaluated]",
			"PR opened: got no run, want [evaluated]",
			"PR reopened: got no run, want [evaluated]",
			"PR base retargeted to main: got no run, want [evaluated]",
			"review comment created: got evaluated, want [no run]",
			"issue comment created: got evaluated, want [no run]",
			"issue comment edited: got evaluated, want [no run]",
		}, findViolations(t, before))
	})

	t.Run("negative control: without edited type, retargeting base to main gets no run", func(t *testing.T) {
		modified := strings.Replace(
			string(raw),
			"types: [opened, synchronize, reopened, edited]",
			"types: [opened, synchronize, reopened]",
			1,
		)
		require.NotEqual(t, string(raw), modified)
		require.Equal(t, []string{
			"PR base retargeted to main: got no run, want [evaluated]",
		}, findViolations(t, parseWorkflow(t, []byte(modified))))
	})

	t.Run("negative control: without job if, PR body and title edits run", func(t *testing.T) {
		withoutIf := parseWorkflow(t, raw)
		withoutIf.Jobs.Refresh.If = ""
		require.Equal(t, []string{
			"PR body edited: got evaluated, want [skipped no run]",
			"PR title edited: got evaluated, want [skipped no run]",
		}, findViolations(t, withoutIf))
	})

	t.Run("negative control: skipping bot reviews without body drops new threads", func(t *testing.T) {
		skipNoBody := parseWorkflow(t, raw)
		skipNoBody.Jobs.Refresh.If = skipBotNoBodyIf
		require.Equal(t, []string{
			"PR body edited: got evaluated, want [skipped no run]",
			"PR title edited: got evaluated, want [skipped no run]",
			"bot review with nil body: got skipped, want [evaluated]",
			"bot review with empty body: got skipped, want [evaluated]",
		}, findViolations(t, skipNoBody))
	})
}
