package main

// Shapes of the Cursor Cloud Agents API v0 (https://cursor.com/docs/cloud-agent/api/endpoints).

type meInfo struct {
	APIKeyName string `json:"apiKeyName"`
	CreatedAt  string `json:"createdAt"`
	UserEmail  string `json:"userEmail"`
}

type repository struct {
	Owner      string `json:"owner"`
	Name       string `json:"name"`
	Repository string `json:"repository"`
}

type agentSource struct {
	Repository string `json:"repository,omitempty"`
	Ref        string `json:"ref,omitempty"`
	PRURL      string `json:"prUrl,omitempty"`
}

type agentTarget struct {
	BranchName            string `json:"branchName,omitempty"`
	URL                   string `json:"url,omitempty"`
	PRURL                 string `json:"prUrl,omitempty"`
	AutoCreatePR          bool   `json:"autoCreatePr"`
	OpenAsCursorGithubApp bool   `json:"openAsCursorGithubApp"`
	SkipReviewerRequest   bool   `json:"skipReviewerRequest"`
}

type agent struct {
	ID        string      `json:"id"`
	Name      string      `json:"name"`
	Status    string      `json:"status"`
	Source    agentSource `json:"source"`
	Target    agentTarget `json:"target"`
	Summary   string      `json:"summary"`
	CreatedAt string      `json:"createdAt"`
}

type agentPage struct {
	Agents     []agent `json:"agents"`
	NextCursor string  `json:"nextCursor"`
}

type message struct {
	ID   string `json:"id"`
	Type string `json:"type"`
	Text string `json:"text"`
}

type artifact struct {
	AbsolutePath string `json:"absolutePath"`
	SizeBytes    int64  `json:"sizeBytes"`
	UpdatedAt    string `json:"updatedAt"`
}

type artifactLink struct {
	URL       string `json:"url"`
	ExpiresAt string `json:"expiresAt"`
}

// launchBody is the POST /v0/agents request.
type launchBody struct {
	Prompt struct {
		Text string `json:"text"`
	} `json:"prompt"`
	Model  string        `json:"model,omitempty"`
	Source agentSource   `json:"source"`
	Target *launchTarget `json:"target,omitempty"`
}

type launchTarget struct {
	AutoCreatePR          *bool  `json:"autoCreatePr,omitempty"`
	OpenAsCursorGithubApp *bool  `json:"openAsCursorGithubApp,omitempty"`
	SkipReviewerRequest   *bool  `json:"skipReviewerRequest,omitempty"`
	BranchName            string `json:"branchName,omitempty"`
	AutoBranch            *bool  `json:"autoBranch,omitempty"`
}

// statusGroup buckets the documented statuses (CREATING, RUNNING, FINISHED, ERROR, EXPIRED) and any newer one.
func statusGroup(status string) string {
	switch status {
	case "CREATING", "RUNNING":
		return "running"
	case "FINISHED":
		return "finished"
	case "ERROR", "EXPIRED":
		return "attention"
	}
	return "other"
}

func active(status string) bool { return statusGroup(status) == "running" }
