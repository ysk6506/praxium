// Package oidc is the verification of the access tokens of an OpenID Connect identity provider (ADR-0221): the product is a resource
// server only. A web page signs the person in with the provider (authorization code with PKCE) and sends the access token it gets as
// "Authorization: Bearer"; this package checks that token (the signature against the keys the provider publishes, the issuer, the audience,
// the times) and turns its claims and the rules of the operator into what a person may do. It keeps no session and sets no cookie, so
// there is nothing for a request from another site to ride on, and it never asks the provider anything about a person: the token says it.
//
// It reads standard-library crypto only, takes its keys from the discovery document of the issuer and the key set that document names,
// and fetches both through a Fetcher, which the composition root gives over the egress client, so the rules of the connections of the
// product hold for the provider too.
package oidc
