package config

import (
	"fmt"
	"strings"
)

// SyntaxError identifies malformed YAML, unsupported YAML structure, or
// unknown configuration fields.
type SyntaxError struct {
	Err error
}

func (e *SyntaxError) Error() string {
	if e == nil || e.Err == nil {
		return "invalid configuration syntax"
	}
	return "invalid configuration syntax: " + e.Err.Error()
}

func (e *SyntaxError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

// ValidationIssue describes one field-level configuration problem.
type ValidationIssue struct {
	Field   string
	Message string
}

// ValidationError reports all detected configuration issues in one pass.
type ValidationError struct {
	Issues []ValidationIssue
}

func (e *ValidationError) Error() string {
	if e == nil || len(e.Issues) == 0 {
		return "configuration is invalid"
	}
	parts := make([]string, 0, len(e.Issues))
	for _, issue := range e.Issues {
		parts = append(parts, fmt.Sprintf("%s: %s", issue.Field, issue.Message))
	}
	return "configuration is invalid: " + strings.Join(parts, "; ")
}
