package docker

import "fmt"

// ValidationError represents a correctable Docker build configuration or
// local filesystem problem.
type ValidationError struct {
	Field   string
	Message string
}

func (e *ValidationError) Error() string {
	if e == nil {
		return "invalid Docker build configuration"
	}
	if e.Field == "" {
		return "invalid Docker build configuration: " + e.Message
	}
	return fmt.Sprintf("invalid Docker build configuration (%s): %s", e.Field, e.Message)
}

// ToolError explains missing or unusable local Docker tooling.
type ToolError struct {
	Tool    string
	Message string
	Err     error
}

func (e *ToolError) Error() string {
	if e == nil {
		return "Docker tooling is unavailable"
	}
	if e.Err != nil {
		return fmt.Sprintf("%s: %s: %v", e.Tool, e.Message, e.Err)
	}
	return fmt.Sprintf("%s: %s", e.Tool, e.Message)
}

func (e *ToolError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}
