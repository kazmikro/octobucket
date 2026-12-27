package mcp

import (
	"context"
	"encoding/json"
	"fmt"
)

type createBucketInput struct {
	connRef

	Name       string `json:"name" jsonschema:"name of the new bucket"`
	ObjectLock bool   `json:"objectLock,omitempty" jsonschema:"enable Object Lock; it cannot be turned off later"`
}

type deleteBucketInput struct {
	bucketRef

	Force bool `json:"force,omitempty" jsonschema:"also delete everything in it, all versions included"`
}

type versioningInput struct {
	bucketRef

	Enabled bool `json:"enabled" jsonschema:"true enables versioning, false suspends it"`
}

type lifecycleInput struct {
	bucketRef

	Rules []map[string]any `json:"rules" jsonschema:"all rules the bucket should have, in the shape bucket_info shows; stored rules left out are removed"`
}

func bucketTools() []tool {
	return []tool{
		{
			name: "create_bucket", title: "Create bucket",
			about:  "Creates a bucket.",
			effect: writes, asks: neverAsks, methods: []string{"bucket.create"},
			add: run(func(ctx context.Context, c *call, in createBucketInput) (any, error) {
				return c.get(ctx, "bucket.create", params{
					"connectionId": in.ConnID, "name": in.Name, "objectLock": in.ObjectLock,
				})
			}),
		},
		{
			name: "delete_bucket", title: "Delete bucket",
			about: "Deletes a bucket; one that is not empty only with force. Asks the user first, " +
				"who types the bucket's name for force.",
			effect: writes, asks: alwaysAsks,
			methods: []string{"connection.list", "object.count", "bucket.delete"},
			add:     run(deleteBucket),
		},
		{
			name: "set_versioning", title: "Change versioning",
			about:  "Enables or suspends versioning of a bucket. Asks the user first.",
			effect: writes, asks: alwaysAsks, methods: []string{"connection.list", "bucket.setVersioning"},
			add: run(setVersioning),
		},
		{
			name: "set_lifecycle", title: "Change lifecycle rules",
			about: "Replaces the lifecycle rules of a bucket, which delete objects on their own later. " +
				"Take the current rules from bucket_info and keep those that should stay. Asks the user first.",
			effect: writes, asks: alwaysAsks,
			methods: []string{"connection.list", "bucket.getLifecycle", "bucket.checkLifecycleRule",
				"bucket.putLifecycle"},
			add: run(setLifecycle),
		},
	}
}

func deleteBucket(ctx context.Context, c *call, in deleteBucketInput) (any, error) {
	conn, err := c.connName(ctx, in.ConnID)
	if err != nil {
		return nil, err
	}
	q := question{title: "Delete " + in.name(conn) + ", if it is empty?", conn: conn}
	if in.Force {
		n, err := c.count(ctx, placeRef(in.bucketRef), "")
		if err != nil {
			return nil, err
		}
		q.title = fmt.Sprintf("Delete %s and all in it (%s)?", in.name(conn), n)
		q.warnings = []string{"cannot be undone, all versions go as well"}
		q.typed = in.Bucket
	}
	if err := c.confirm(q); err != nil {
		return nil, err
	}
	if err := c.rpc(ctx, "bucket.delete", params{
		"connectionId": in.ConnID, "name": in.Bucket, "force": in.Force,
	}, nil); err != nil {
		return nil, err
	}
	return params{"deleted": true}, nil
}

func setVersioning(ctx context.Context, c *call, in versioningInput) (any, error) {
	conn, err := c.connName(ctx, in.ConnID)
	if err != nil {
		return nil, err
	}
	status := "Suspended"
	q := question{
		title:    "Suspend versioning of " + in.name(conn) + "?",
		warnings: []string{"what is overwritten or deleted from then on is lost"},
		conn:     conn,
	}
	if in.Enabled {
		status = "Enabled"
		q = question{
			title:    "Enable versioning of " + in.name(conn) + "?",
			warnings: []string{"it can only be suspended later; old versions take up space"},
			conn:     conn,
		}
	}
	if err := c.confirm(q); err != nil {
		return nil, err
	}
	if err := c.rpc(ctx, "bucket.setVersioning", with(in.params(), params{"status": status}), nil); err != nil {
		return nil, err
	}
	return params{"versioning": status}, nil
}

func setLifecycle(ctx context.Context, c *call, in lifecycleInput) (any, error) {
	conn, err := c.connName(ctx, in.ConnID)
	if err != nil {
		return nil, err
	}
	var stored struct {
		Rules    []json.RawMessage `json:"rules"`
		Revision string            `json:"revision"`
	}
	if err := c.rpc(ctx, "bucket.getLifecycle", in.params(), &stored); err != nil {
		return nil, err
	}
	rules := make([]json.RawMessage, 0, len(in.Rules))
	for i, r := range in.Rules {
		var check struct {
			Field  string         `json:"field"`
			Reason string         `json:"reason"`
			Params map[string]any `json:"params"`
		}
		if err := c.rpc(ctx, "bucket.checkLifecycleRule",
			with(in.params(), params{"rule": r}), &check); err != nil {
			return nil, err
		}
		if check.Reason != "" {
			return nil, fmt.Errorf("rule %d is not valid: %s (field %s) %v", i+1, check.Reason, check.Field, check.Params)
		}
		b, err := json.Marshal(r)
		if err != nil {
			return nil, fmt.Errorf("encode the rule: %w", err)
		}
		rules = append(rules, b)
	}
	diff, err := compare(stored.Rules, rules)
	if err != nil {
		return nil, err
	}
	if diff.none() {
		return params{"changed": false}, nil
	}
	details, err := diff.details()
	if err != nil {
		return nil, err
	}
	if err := c.confirm(question{
		title:    fmt.Sprintf("Change lifecycle rules (%s) of %s?", diff.counts(), in.name(conn)),
		warnings: []string{"the provider deletes what the rules match"},
		conn:     conn,
		details:  details,
		state:    stored.Revision,
	}); err != nil {
		return nil, err
	}
	out, err := c.get(ctx, "bucket.putLifecycle",
		with(in.params(), params{"rules": rules, "revision": stored.Revision}))
	if err != nil {
		return nil, err
	}
	return params{"changed": true, "warnings": out["warnings"]}, nil
}
