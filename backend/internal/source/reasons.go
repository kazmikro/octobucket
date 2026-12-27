package source

// Reason is a code for why a feature is partial, disabled or unsupported (or
// a remark on a supported one). Clients translate the codes; Reasons is the
// list they must cover.
type Reason string

const (
	// The probe.
	ReasonProbeNotImplemented Reason = "probeNotImplemented"
	ReasonSSECRefusedByServer Reason = "sseCRefusedByServer"
	ReasonSSECBlockedByBucket Reason = "sseCBlockedByBucket"

	// Provider matrices.
	ReasonSSECBlockedByDefault Reason = "sseCBlockedByDefault"
	ReasonSSECHTTPSOnly        Reason = "sseCHttpsOnly"
	// ReasonSSECEmptyPlain: empty objects (folder markers, empty files) are
	// stored without the customer key they are written with.
	ReasonSSECEmptyPlain             Reason = "sseCEmptyPlain"
	ReasonMarkersDoNotStack          Reason = "markersDoNotStack"
	ReasonHideMarkers                Reason = "hideMarkers"
	ReasonVersioningAlwaysOn         Reason = "versioningAlwaysOn"
	ReasonLockOutsideS3API           Reason = "lockOutsideS3Api"
	ReasonLifecycleNoAbortIncomplete Reason = "lifecycleNoAbortIncomplete"
	ReasonLifecycleRuleSubset        Reason = "lifecycleRuleSubset"
	ReasonLifecycleExpirationOnly    Reason = "lifecycleExpirationAndAbortOnly"
	ReasonLifecycleOutsideS3API      Reason = "lifecycleOutsideS3Api"
	ReasonPolicyConditionSubset      Reason = "policyConditionSubset"
	ReasonPoliciesViaAPITokens       Reason = "policiesViaApiTokens"
	// ReasonKeyGrantsNotByKey: the provider's bucket policies do not name
	// access keys, so a policy cannot give one key access.
	ReasonKeyGrantsNotByKey Reason = "keyGrantsNotByKey"
	// ReasonStorageClassesSubset comes with the classes in params.classes.
	ReasonStorageClassesSubset Reason = "storageClassesSubset"
	// ReasonMoveNeedsConditionalDelete: a move removes its source only on
	// the condition that it is still the object copied, which the provider
	// cannot set.
	ReasonMoveNeedsConditionalDelete Reason = "moveNeedsConditionalDelete"
	// ReasonMoveVersioned: the bucket has or had versioning, and a move
	// cannot remove a source from it without leaving its history behind
	// (ProblemMoveVersioned).
	ReasonMoveVersioned Reason = "moveVersionedBucket"
	// ReasonKeysForwardedOnRedirect: the job runner would send a customer
	// key on to wherever a redirect points.
	ReasonKeysForwardedOnRedirect Reason = "keysForwardedOnRedirect"

	// Kinds other than S3.
	// ReasonNotInThisVersion means the kind could have it, but Octobucket does
	// not offer it for the kind yet.
	ReasonNotInThisVersion Reason = "notInThisVersion"
	// ReasonNotApplicable means the feature belongs to another kind of storage.
	ReasonNotApplicable Reason = "notApplicable"
	// ReasonCopyThroughClient means copies within the storage pass through
	// this computer: the protocol has no copy on the server.
	ReasonCopyThroughClient Reason = "copyThroughClient"
	// ReasonMoveNoReplace: a move renames only onto a free name; an
	// existing file is not replaced (FTP, SFTP).
	ReasonMoveNoReplace Reason = "moveNoReplace"
	// ReasonReplaceRefused: an existing file is not written over (FTP).
	ReasonReplaceRefused Reason = "replaceRefused"
	// ReasonEmptyFoldersOnly: only empty folders can be deleted (SFTP).
	ReasonEmptyFoldersOnly Reason = "emptyFoldersOnly"
)

func Reasons() []Reason {
	return []Reason{
		ReasonProbeNotImplemented, ReasonSSECRefusedByServer, ReasonSSECBlockedByBucket,
		ReasonSSECBlockedByDefault, ReasonSSECHTTPSOnly, ReasonSSECEmptyPlain,
		ReasonMarkersDoNotStack, ReasonHideMarkers, ReasonVersioningAlwaysOn,
		ReasonLockOutsideS3API,
		ReasonLifecycleNoAbortIncomplete, ReasonLifecycleRuleSubset,
		ReasonLifecycleExpirationOnly, ReasonLifecycleOutsideS3API,
		ReasonPolicyConditionSubset, ReasonPoliciesViaAPITokens,
		ReasonKeyGrantsNotByKey,
		ReasonStorageClassesSubset, ReasonMoveNeedsConditionalDelete, ReasonMoveVersioned,
		ReasonKeysForwardedOnRedirect,
		ReasonNotInThisVersion, ReasonNotApplicable, ReasonCopyThroughClient, ReasonEmptyFoldersOnly,
		ReasonMoveNoReplace, ReasonReplaceRefused,
	}
}
