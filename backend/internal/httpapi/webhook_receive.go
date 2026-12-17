package httpapi

import "strings"

// The call of a receiving webhook (ADR-0107, ADR-0256): POST /v1/sources/{source_id}/webhooks/{webhook_id}:receive, which the product that holds a key of the
// webhook calls and a person does not. It has no login: the caller proves itself with the key of the webhook (a signature or a token), and the entrance
// that checks that is the package hookin, mounted by the composition root (Config.Mounts, with hookin.Match), which gives it the path before anything of
// this server looks at the call: the body limit of the webhook is its own, the room of its calls is its own, and an unproven caller holds nothing of this
// server's. So the route is in the table for the contract to name it, and it answers only in a server that has no entrance: the one that was not started with
// -source-ingestion (a source that is not read has no webhook to receive).

const webhookReceivePath = "/v1/sources/{source_id}/webhooks/{webhook_id}:receive"

// webhookReceiveRoute is the declaration of the call of a webhook.
func webhookReceiveRoute() routeSpec {
	return routeSpec{method: "POST", path: webhookReceivePath, roles: anyone, handle: (*call).webhookNotReceived, mux: "/v1/sources/{source_id}/webhooks/{webhook_action}"}
}

// webhookNotReceived is the answer of a server that mounts no entrance of the webhooks: it says that the part is off.
func (c *call) webhookNotReceived() {
	if !strings.HasSuffix(c.r.URL.Path, ":receive") {
		c.notFound("route", c.r.URL.Path)
		return
	}
	c.featureOff(featureIngest)
}
