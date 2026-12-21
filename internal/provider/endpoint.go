package provider

import "context"

type Template struct {
	ID         string `json:"id"`
	Purpose    string `json:"purpose"`
	Path       string `json:"path"`
	Credential bool   `json:"credential"`
	Project    string `json:"project"`
}

func EndpointModels() Template {
	return Template{ID: "models", Purpose: "models", Path: "/v1/models", Project: "models.openai"}
}

type Host interface {
	Fetch(context.Context, string) ([]string, error)
}

func Models(ctx context.Context, host Host) ([]string, error) {
	return host.Fetch(ctx, EndpointModels().ID)
}
