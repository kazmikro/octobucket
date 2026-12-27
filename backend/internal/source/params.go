package source

// Keys of Feature.Params, by feature.
const (
	// versioning: bool, whether versioning can be suspended once enabled.
	ParamCanSuspend = "canSuspend"

	// objectLock: the retention modes ([]string), and the longest default
	// retention in days and in years (int). maxDays is also a lifecycle param.
	ParamModes    = "modes"
	ParamMaxDays  = "maxDays"
	ParamMaxYears = "maxYears"

	// lifecycle: bool, whether rules can abort incomplete uploads, and
	// whether a bucket can be emptied by lifecycle rules.
	ParamAbortIncomplete = "abortIncomplete"
	ParamEmptyByRules    = "emptyByRules"
	// lifecycle also: the most days of a rule's actions (ParamMaxDays) and
	// the most noncurrent versions a rule can keep (int).
	ParamMaxNewerVersions = "maxNewerVersions"
	// lifecycle also: bool, whether a rule can filter by tags, and whether it
	// can act on noncurrent versions and delete markers.
	ParamTagFilters = "tagFilters"
	ParamNoncurrent = "noncurrent"

	// policies: the bucket's ARN for policy templates (only in the profile
	// of a bucket); bool, whether a policy can refuse uploads without a
	// customer key; and how long a policy change takes to apply (int, 0: at
	// once).
	ParamARN               = "arn"
	ParamCustomerKeyPolicy = "customerKeyPolicy"
	ParamDelaySeconds      = "delaySeconds"

	// keyGrants: the fields that name a key ([]Field, values sent as
	// strings by field id) and the access levels a grant can give
	// ([]string, KeyGrantLevels).
	ParamFields = "fields"
	ParamLevels = "levels"

	// storageClasses: []string, the classes the provider offers; absent
	// when it does not limit them.
	ParamClasses = "classes"

	// multipartUploads: the age in days aborting old uploads suggests, and
	// the most days it accepts (int).
	ParamOlderThanDays    = "olderThanDays"
	ParamMaxOlderThanDays = "maxOlderThanDays"
)
