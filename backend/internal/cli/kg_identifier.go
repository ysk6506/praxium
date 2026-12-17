package cli

import (
	"context"
	"encoding/json"
	"fmt"
)

// objectOfIdentifier finds the id of the object that holds an identifier (scheme:value), or says that nobody does.
func objectOfIdentifier(ctx context.Context, c *Client, rf *readFlags, text string) (string, error) {
	ident, err := identifierBody(text)
	if err != nil {
		return "", err
	}
	body := rf.body()
	body["identifier"], body["limit"], body["shape"] = ident, 1, "items"
	env, err := c.Post(ctx, kgPath(rf.kg)+"/objects:search", body)
	if err != nil {
		return "", err
	}
	var rows []map[string]any
	if err := json.Unmarshal(env.Data, &rows); err != nil {
		return "", transportError{err: err}
	}
	if len(rows) == 0 {
		return "", usageError{msg: fmt.Sprintf("no object holds the identifier %q", text)}
	}
	id, _ := rows[0]["object_id"].(string)
	return id, nil
}
