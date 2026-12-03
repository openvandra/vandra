package cloudflare

import (
	"bytes"
	"context"
	"encoding/json"
	"mime/multipart"
	"net/textproto"
	"strconv"
)

type binding struct {
	Type      string  `json:"type"`
	Name      string  `json:"name"`
	ClassName string  `json:"class_name,omitempty"`
	Text      *string `json:"text,omitempty"`
}

type metadata struct {
	MainModule        string    `json:"main_module"`
	CompatibilityDate string    `json:"compatibility_date"`
	Bindings          []binding `json:"bindings"`
	Migrations        any       `json:"migrations,omitempty"`
	Tags              []string  `json:"tags"`
}

// upload puts the Worker as an ES module, with its bindings and the
// migrations still to apply over the script's current migration tag.
func (c *client) upload(ctx context.Context, account, name, currentTag, page, origins, networks string, built int64, domain string) error {
	migs, err := migrations(currentTag)
	if err != nil {
		return err
	}
	meta := metadata{
		MainModule:        mainModule,
		CompatibilityDate: compatibilityDate,
		Migrations:        migs,
		Tags:              []string{versionTag + version(c.module), builtTag + strconv.FormatInt(built, 10), servesTag + serving(page, origins, networks)},
	}
	for _, do := range durableObjects {
		meta.Bindings = append(meta.Bindings, binding{Type: "durable_object_namespace", Name: do.binding, ClassName: do.class})
	}
	discovery, sameNetwork := "on", "address"
	deployed := deployment(version(c.module), name, serving(page, origins, networks))
	meta.Bindings = append(meta.Bindings,
		binding{Type: "plain_text", Name: domainVar, Text: &domain},
		binding{Type: "plain_text", Name: discoveryVar, Text: &discovery},
		binding{Type: "plain_text", Name: originsVar, Text: &origins},
		binding{Type: "plain_text", Name: pageVar, Text: &page},
		binding{Type: "plain_text", Name: sameNetworkVar, Text: &sameNetwork},
		binding{Type: "plain_text", Name: networksVar, Text: &networks},
		binding{Type: "plain_text", Name: deploymentVar, Text: &deployed})
	metaJSON, err := json.Marshal(meta)
	if err != nil {
		return err
	}

	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	if err := form.WriteField("metadata", string(metaJSON)); err != nil {
		return err
	}
	part, err := form.CreatePart(textproto.MIMEHeader{
		"Content-Disposition": {`form-data; name="` + mainModule + `"; filename="` + mainModule + `"`},
		"Content-Type":        {"application/javascript+module"},
	})
	if err != nil {
		return err
	}
	if _, err := part.Write(c.module); err != nil {
		return err
	}
	if err := form.Close(); err != nil {
		return err
	}
	return c.call(ctx, "PUT", "/accounts/"+account+"/workers/scripts/"+name, form.FormDataContentType(), body.Bytes(), nil)
}
