package builtin

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/google/go-cmp/cmp"

	"octobucket/backend/internal/provider/testdir"
	"octobucket/backend/internal/s3kind"
	"octobucket/backend/internal/s3x"
	"octobucket/backend/internal/source"
)

func s3Providers(t *testing.T) []s3kind.Provider {
	t.Helper()
	var out []s3kind.Provider
	for _, p := range DebugRegistry().Providers() {
		sp, ok := p.(s3kind.Provider)
		if p.Kind() == s3kind.KindID && !ok {
			t.Fatalf("DebugRegistry() provider %s is of the S3 kind, want an s3kind.Provider", p.ID())
		}
		if ok {
			out = append(out, sp)
		}
	}
	return out
}

// The UI offers the providers in this order (its tests assume Hetzner first).
func TestRegistryOrder(t *testing.T) {
	var ids []string
	for _, p := range Registry().Providers() {
		ids = append(ids, p.ID())
	}
	want := []string{"hetzner", "aws", "r2", "b2", "minio", "rustfs", "custom", "ftpserver", "sftpserver"}
	if diff := cmp.Diff(want, ids); diff != "" {
		t.Errorf("Registry().Providers() mismatch (-want +got):\n%s", diff)
	}
}

// Start builds a runtime for every kind of both registries: the runtimes
// need no connection to be built, only to work.
func TestStartGivesEveryKindARuntime(t *testing.T) {
	for name, reg := range map[string]*source.Registry{"Registry": Registry(), "DebugRegistry": DebugRegistry()} {
		if got := reg.Runtimes(); len(got) != 0 {
			t.Errorf("%s().Runtimes() before Start = %v, want none", name, got)
		}
		if err := reg.Start(source.Env{}); err != nil {
			t.Fatalf("%s().Start(): %v", name, err)
		}
		for _, p := range reg.Providers() {
			if _, ok := reg.Runtime(p.Kind()); !ok {
				t.Errorf("%s(): no runtime of kind %s after Start", name, p.Kind())
			}
		}
		if err := reg.Close(); err != nil {
			t.Errorf("%s().Close(): %v", name, err)
		}
	}
}

// The testdir kind is there only for a backend started with -debug-api.
func TestDebugRegistry(t *testing.T) {
	var testIDs []string
	for _, p := range testList() {
		testIDs = append(testIDs, p.ID())
		if _, ok := Registry().Provider(p.ID()); ok {
			t.Errorf("Registry().Provider(%s) found, want it only with -debug-api", p.ID())
		}
	}
	reg := DebugRegistry()
	if err := reg.Start(source.Env{}); err != nil {
		t.Fatalf("Start(): %v", err)
	}
	ps := reg.Providers()
	var lastIDs []string
	for _, p := range ps[max(0, len(ps)-len(testIDs)):] {
		lastIDs = append(lastIDs, p.ID())
	}
	if len(ps) != len(s3DebugList())+len(otherList())+len(testIDs) || !slices.Equal(lastIDs, testIDs) {
		t.Errorf("DebugRegistry().Providers() = %v, want the S3 ones and %v last", ps, testIDs)
	}
	if _, ok := reg.Runtime(testdir.KindID); !ok {
		t.Errorf("DebugRegistry().Runtime(%s) not found", testdir.KindID)
	}
	d, _ := reg.Descriptor(testdir.ID)
	if d.Kind != testdir.KindID {
		t.Errorf("Descriptor(%s).Kind = %s, want %s", testdir.ID, d.Kind, testdir.KindID)
	}
	if len(d.Form) != 2 {
		t.Errorf("len(Descriptor(%s).Form) = %d, want 2", testdir.ID, len(d.Form))
	}
}

func TestPresetsHaveNonNilRegions(t *testing.T) {
	for _, p := range s3Providers(t) {
		if p.Preset().Regions == nil {
			t.Errorf("Preset(%s).Regions = nil, want an empty slice (JSON null breaks the UI)", p.ID())
		}
	}
}

func TestPresetsAreCopies(t *testing.T) {
	for _, p := range s3Providers(t) {
		pr := p.Preset()
		pr.DefaultRegion = "changed"
		if len(pr.Regions) > 0 {
			pr.Regions[0].ID = "changed"
		}
		again := p.Preset()
		if again.DefaultRegion == "changed" || len(again.Regions) > 0 && again.Regions[0].ID == "changed" {
			t.Errorf("Preset(%s) = %+v after a caller changed its copy, want the original", p.ID(), again)
		}
	}
}

func TestPresetDefaultRegionIsOffered(t *testing.T) {
	for _, p := range s3Providers(t) {
		pr := p.Preset()
		if pr.DefaultRegion == "" {
			t.Errorf("Preset(%s).DefaultRegion is empty", p.ID())
		}
		if len(pr.Regions) > 0 && !slices.ContainsFunc(pr.Regions,
			func(r s3kind.Region) bool { return r.ID == pr.DefaultRegion }) {
			t.Errorf("Preset(%s).Regions = %v, want them to offer the default region %s",
				p.ID(), pr.Regions, pr.DefaultRegion)
		}
	}
}

// What sets the providers apart in how the core treats them.
func TestQuirks(t *testing.T) {
	tests := []struct {
		giveID            string
		wantRegional      bool
		wantSDKChecksums  bool
		wantRclone        string
		wantGlobalBuckets bool
		wantNoAbort       bool
		wantNoSuspend     bool
	}{
		{giveID: "hetzner", wantRclone: "Other"},
		{
			giveID:            "aws",
			wantRegional:      true,
			wantSDKChecksums:  true,
			wantRclone:        "AWS",
			wantGlobalBuckets: true,
		},
		{giveID: "r2", wantRclone: "Cloudflare"},
		{giveID: "b2", wantRclone: "Other", wantNoSuspend: true},
		{giveID: "minio", wantRclone: "Minio", wantNoAbort: true},
		{giveID: "rustfs", wantRclone: "Other"},
		{giveID: "custom", wantRclone: "Other"},
	}
	reg := DebugRegistry()
	for _, tt := range tests {
		t.Run(tt.giveID, func(t *testing.T) {
			p, ok := s3kind.Lookup(reg, tt.giveID)
			if !ok {
				t.Fatalf("Lookup(%s) not found", tt.giveID)
			}
			q := p.Quirks()
			var o s3.Options
			q.ConfigureClient(&o)
			sdkChecksums := o.RequestChecksumCalculation == 0 && o.ResponseChecksumValidation == 0
			whenRequired := o.RequestChecksumCalculation == aws.RequestChecksumCalculationWhenRequired &&
				o.ResponseChecksumValidation == aws.ResponseChecksumValidationWhenRequired
			if sdkChecksums != tt.wantSDKChecksums || !sdkChecksums && !whenRequired {
				t.Errorf("ConfigureClient() checksums = %v/%v, want SDK defaults %v, otherwise when required",
					o.RequestChecksumCalculation, o.ResponseChecksumValidation, tt.wantSDKChecksums)
			}
			if got := q.RegionalBuckets(); got != tt.wantRegional {
				t.Errorf("RegionalBuckets() = %v, want %v", got, tt.wantRegional)
			}
			if got := q.RcloneProvider(); got != tt.wantRclone {
				t.Errorf("RcloneProvider() = %q, want %q", got, tt.wantRclone)
			}
			if got := !q.LifecycleLimits().AbortIncomplete; got != tt.wantNoAbort {
				t.Errorf("LifecycleLimits().AbortIncomplete forbidden = %v, want %v", got, tt.wantNoAbort)
			}
			if got := !q.VersioningLimits().CanSuspend; got != tt.wantNoSuspend {
				t.Errorf("VersioningLimits().CanSuspend forbidden = %v, want %v", got, tt.wantNoSuspend)
			}
			a, b := q.BucketNamespace("https://a.example.com"), q.BucketNamespace("https://b.example.com")
			if got := a == b; got != tt.wantGlobalBuckets {
				t.Errorf("BucketNamespace() = %q and %q for two endpoints: same = %v, want %v",
					a, b, got, tt.wantGlobalBuckets)
			}
		})
	}
}

func matrixEntry(t *testing.T, providerID string, id source.FeatureID) source.Feature {
	t.Helper()
	m, ok := DebugRegistry().Matrix(providerID)
	if !ok {
		t.Fatalf("Matrix(%s) not found", providerID)
	}
	for _, f := range m {
		if f.ID == id {
			return f
		}
	}
	t.Fatalf("Matrix(%s) has no %s", providerID, id)
	return source.Feature{}
}

// The registry gives every feature of the vocabulary an entry; every S3
// provider offers the basics.
func TestMatricesOfferTheBasics(t *testing.T) {
	basics := []source.FeatureID{
		source.FeatureBuckets, source.FeatureBrowse, source.FeatureTransfers, source.FeatureSync,
	}
	for _, p := range s3Providers(t) {
		m, _ := DebugRegistry().Matrix(p.ID())
		if len(m) != len(source.Features()) {
			t.Errorf("len(Matrix(%s)) = %d, want %d", p.ID(), len(m), len(source.Features()))
		}
		for _, id := range basics {
			if f := matrixEntry(t, p.ID(), id); f.Status != source.StatusSupported {
				t.Errorf("Matrix(%s) %s = %+v, want status %s", p.ID(), id, f, source.StatusSupported)
			}
		}
	}
}

func TestMatrixEntries(t *testing.T) {
	tests := []struct {
		giveProvider string
		giveFeature  source.FeatureID
		wantStatus   source.Status
		wantReason   source.Reason
		wantParams   map[string]any
	}{
		{
			giveProvider: "aws",
			giveFeature:  source.FeatureSSEC,
			wantStatus:   source.StatusPartial,
			wantReason:   source.ReasonSSECBlockedByDefault,
		},
		{
			giveProvider: "r2",
			giveFeature:  source.FeatureVersioning,
			wantStatus:   source.StatusUnsupported,
		},
		{
			giveProvider: "r2",
			giveFeature:  source.FeaturePolicies,
			wantStatus:   source.StatusUnsupported,
			wantReason:   source.ReasonPoliciesViaAPITokens,
		},
		{
			giveProvider: "r2",
			giveFeature:  source.FeatureStorageClasses,
			wantStatus:   source.StatusPartial,
			wantReason:   source.ReasonStorageClassesSubset,
			wantParams:   map[string]any{source.ParamClasses: []string{"STANDARD", "STANDARD_IA"}},
		},
		{
			giveProvider: "b2",
			giveFeature:  source.FeatureVersioning,
			wantStatus:   source.StatusPartial,
			wantReason:   source.ReasonVersioningAlwaysOn,
		},
		{
			giveProvider: "b2",
			giveFeature:  source.FeatureLifecycle,
			wantStatus:   source.StatusUnsupported,
			wantReason:   source.ReasonLifecycleOutsideS3API,
		},
		{
			giveProvider: "minio",
			giveFeature:  source.FeatureLifecycle,
			wantStatus:   source.StatusPartial,
			wantReason:   source.ReasonLifecycleNoAbortIncomplete,
		},
		{
			giveProvider: "minio",
			giveFeature:  source.FeatureSSEC,
			wantStatus:   source.StatusSupported,
			wantReason:   source.ReasonSSECHTTPSOnly,
		},
		{
			giveProvider: "hetzner",
			giveFeature:  source.FeatureLifecycle,
			wantStatus:   source.StatusPartial,
			wantReason:   source.ReasonLifecycleRuleSubset,
		},
		{
			giveProvider: "hetzner",
			giveFeature:  source.FeatureStorageClasses,
			wantStatus:   source.StatusUnsupported,
		},
		{
			giveProvider: "custom",
			giveFeature:  source.FeatureObjectLock,
			wantStatus:   source.StatusUnknown,
		},
		{
			giveProvider: "minio",
			giveFeature:  source.FeatureDeleteFolders,
			wantStatus:   source.StatusSupported,
		},
		{
			giveProvider: "ftpserver",
			giveFeature:  source.FeatureDeleteFolders,
			wantStatus:   source.StatusSupported,
		},
		{
			giveProvider: "ftpserver",
			giveFeature:  source.FeatureReplaceFiles,
			wantStatus:   source.StatusUnsupported,
			wantReason:   source.ReasonReplaceRefused,
		},
		{
			giveProvider: "sftpserver",
			giveFeature:  source.FeatureReplaceFiles,
			wantStatus:   source.StatusSupported,
		},
		{
			giveProvider: "minio",
			giveFeature:  source.FeatureReplaceFiles,
			wantStatus:   source.StatusSupported,
		},
		{
			giveProvider: "sftpserver",
			giveFeature:  source.FeatureDeleteFolders,
			wantStatus:   source.StatusPartial,
			wantReason:   source.ReasonEmptyFoldersOnly,
		},
	}
	for _, tt := range tests {
		t.Run(tt.giveProvider+"/"+string(tt.giveFeature), func(t *testing.T) {
			f := matrixEntry(t, tt.giveProvider, tt.giveFeature)
			if f.Status != tt.wantStatus {
				t.Errorf("Matrix(%s) %s status = %s, want %s",
					tt.giveProvider, tt.giveFeature, f.Status, tt.wantStatus)
			}
			if f.Reason != tt.wantReason {
				t.Errorf("Matrix(%s) %s reason = %q, want %q",
					tt.giveProvider, tt.giveFeature, f.Reason, tt.wantReason)
			}
			if f.Source != source.OriginMatrix {
				t.Errorf("Matrix(%s) %s source = %s, want %s",
					tt.giveProvider, tt.giveFeature, f.Source, source.OriginMatrix)
			}
			if diff := cmp.Diff(tt.wantParams, f.Params); diff != "" {
				t.Errorf("Matrix(%s) %s params mismatch (-want +got):\n%s",
					tt.giveProvider, tt.giveFeature, diff)
			}
		})
	}
}

// Move is offered where a move can remove its sources: on S3 only with a
// conditional delete, which only AWS has.
func TestMoveEntries(t *testing.T) {
	tests := []struct {
		giveProvider string
		wantStatus   source.Status
		wantReason   source.Reason
	}{
		{"aws", source.StatusSupported, ""},
		{"minio", source.StatusUnsupported, source.ReasonMoveNeedsConditionalDelete},
		{"rustfs", source.StatusSupported, ""},
		{"hetzner", source.StatusUnsupported, source.ReasonMoveNeedsConditionalDelete},
		{"r2", source.StatusUnsupported, source.ReasonMoveNeedsConditionalDelete},
		{"b2", source.StatusUnsupported, source.ReasonMoveNeedsConditionalDelete},
		{"custom", source.StatusUnsupported, source.ReasonMoveNeedsConditionalDelete},
		{"ftpserver", source.StatusPartial, source.ReasonMoveNoReplace},
		{"sftpserver", source.StatusPartial, source.ReasonMoveNoReplace},
		{"testpaths", source.StatusSupported, ""},
	}
	for _, tt := range tests {
		t.Run(tt.giveProvider, func(t *testing.T) {
			f := matrixEntry(t, tt.giveProvider, source.FeatureMove)
			if f.Status != tt.wantStatus || f.Reason != tt.wantReason {
				t.Errorf("Matrix(%s) move = %s %q, want %s %q",
					tt.giveProvider, f.Status, f.Reason, tt.wantStatus, tt.wantReason)
			}
		})
	}
	for _, p := range s3Providers(t) {
		want := s3kind.MoveFeature(p.Quirks())
		if f := matrixEntry(t, p.ID(), source.FeatureMove); f.Status != want.Status || f.Reason != want.Reason {
			t.Errorf("Matrix(%s) move = %s %q, want %s %q as its quirks say",
				p.ID(), f.Status, f.Reason, want.Status, want.Reason)
		}
	}
}

// The S3 runtime refuses customer keys in jobs, and every S3 matrix says so;
// kinds without customer keys have no syncKeys.
func TestSyncKeysEntries(t *testing.T) {
	var rt source.RemoteKeyChecker = s3x.Runtime{}
	if err := rt.CheckRemoteKey("dest"); err == nil {
		t.Fatal("s3x.Runtime.CheckRemoteKey() = nil, want a refusal: update the S3 matrices")
	}
	for _, p := range s3Providers(t) {
		f := matrixEntry(t, p.ID(), source.FeatureSyncKeys)
		if f.Status != source.StatusUnsupported || f.Reason != source.ReasonKeysForwardedOnRedirect {
			t.Errorf("Matrix(%s) syncKeys = %s %q, want unsupported %q",
				p.ID(), f.Status, f.Reason, source.ReasonKeysForwardedOnRedirect)
		}
	}
	for _, id := range []string{"ftpserver", "sftpserver"} {
		if f := matrixEntry(t, id, source.FeatureSyncKeys); f.Reason != source.ReasonNotApplicable {
			t.Errorf("Matrix(%s) syncKeys = %+v, want not applicable", id, f)
		}
	}
}

// A provider offers key grants exactly when its quirks name keys, and only
// with bucket policies.
func TestKeyGrantEntries(t *testing.T) {
	for _, p := range s3Providers(t) {
		f := matrixEntry(t, p.ID(), source.FeatureKeyGrants)
		hasHook := p.Quirks().KeyPrincipals() != nil
		if offered := f.Status != source.StatusUnsupported; offered != hasHook {
			t.Errorf("Matrix(%s) keyGrants = %s, want offered: %v (KeyPrincipals() != nil)",
				p.ID(), f.Status, hasHook)
		}
		if !hasHook {
			continue
		}
		if pol := matrixEntry(t, p.ID(), source.FeaturePolicies); pol.Status == source.StatusUnsupported {
			t.Errorf("Matrix(%s) keyGrants = %s with policies unsupported", p.ID(), f.Status)
		}
		if len(p.Quirks().KeyPrincipals().Fields()) == 0 {
			t.Errorf("%s KeyPrincipals().Fields() is empty, want the fields that name a key", p.ID())
		}
	}
}

// Every feature an S3 provider offers comes with the params clients rely on.
func TestProfileParams(t *testing.T) {
	want := map[source.FeatureID][]string{
		source.FeatureVersioning: {source.ParamCanSuspend},
		source.FeatureLifecycle:  {source.ParamAbortIncomplete, source.ParamEmptyByRules},
		source.FeatureObjectLock: {source.ParamModes, source.ParamMaxDays, source.ParamMaxYears},
		source.FeaturePolicies:   {source.ParamCustomerKeyPolicy, source.ParamDelaySeconds},
		source.FeatureKeyGrants:  {source.ParamFields, source.ParamLevels},
	}
	for _, p := range s3Providers(t) {
		m, _ := DebugRegistry().Matrix(p.ID())
		for _, f := range s3kind.WithParams(m, p.Quirks(), "") {
			if f.Status == source.StatusUnsupported {
				if f.Params != nil {
					t.Errorf("WithParams(%s) %s params = %v, want none: the feature is unsupported",
						p.ID(), f.ID, f.Params)
				}
				continue
			}
			for _, k := range want[f.ID] {
				if _, ok := f.Params[k]; !ok {
					t.Errorf("WithParams(%s) %s params = %v, want %s", p.ID(), f.ID, f.Params, k)
				}
			}
		}
	}
}

// What a client sees in the profile of MinIO and B2 comes from the quirks.
func TestProfileParamsOfLimitedProviders(t *testing.T) {
	tests := []struct {
		giveProvider string
		giveFeature  source.FeatureID
		wantStatus   source.Status
		wantReason   source.Reason
		wantParams   map[string]any
	}{
		{
			giveProvider: "b2",
			giveFeature:  source.FeatureVersioning,
			wantStatus:   source.StatusPartial,
			wantReason:   source.ReasonVersioningAlwaysOn,
			wantParams:   map[string]any{source.ParamCanSuspend: false},
		},
		{
			giveProvider: "minio",
			giveFeature:  source.FeatureVersioning,
			wantStatus:   source.StatusSupported,
			wantParams:   map[string]any{source.ParamCanSuspend: true},
		},
		{
			giveProvider: "minio",
			giveFeature:  source.FeatureLifecycle,
			wantStatus:   source.StatusPartial,
			wantReason:   source.ReasonLifecycleNoAbortIncomplete,
			wantParams: map[string]any{
				source.ParamAbortIncomplete: false, source.ParamEmptyByRules: true,
				source.ParamMaxDays: int32(36500), source.ParamMaxNewerVersions: int32(100),
				source.ParamTagFilters: true, source.ParamNoncurrent: true,
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.giveProvider+"/"+string(tt.giveFeature), func(t *testing.T) {
			p, ok := s3kind.Lookup(DebugRegistry(), tt.giveProvider)
			if !ok {
				t.Fatalf("Lookup(%s) not found", tt.giveProvider)
			}
			m, _ := DebugRegistry().Matrix(tt.giveProvider)
			for _, f := range s3kind.WithParams(m, p.Quirks(), "") {
				if f.ID != tt.giveFeature {
					continue
				}
				if f.Status != tt.wantStatus || f.Reason != tt.wantReason {
					t.Errorf("WithParams(%s) %s = %s/%s, want %s/%s",
						tt.giveProvider, f.ID, f.Status, f.Reason, tt.wantStatus, tt.wantReason)
				}
				if diff := cmp.Diff(tt.wantParams, f.Params); diff != "" {
					t.Errorf("WithParams(%s) %s params mismatch (-want +got):\n%s", tt.giveProvider, f.ID, diff)
				}
			}
		})
	}
}

// Every descriptor carries what clients show, with keys of its own; and a
// provider's preset passes the kind's normalization once the user has typed
// in what it asks for.
func TestDescriptors(t *testing.T) {
	reg := DebugRegistry()
	keys := make(map[string]string)
	for _, d := range reg.Descriptors() {
		if d.Badge == "" || d.Name.Text == "" || d.Hint.Text == "" {
			t.Errorf("Descriptor(%s) = %+v, want a badge, name and hint", d.ID, d)
		}
		for _, tx := range d.Texts() {
			if tx.Key == "" {
				t.Errorf("Descriptor(%s) text %q has no key", d.ID, tx.Text)
			}
			if prev, dup := keys[tx.Key]; dup && prev != tx.Text {
				t.Errorf("Descriptor(%s) key %s means %q, earlier %q", d.ID, tx.Key, tx.Text, prev)
			}
			keys[tx.Key] = tx.Text
		}
		if len(d.Form) == 0 {
			t.Errorf("Descriptor(%s).Form is empty, want the fields of the connection form", d.ID)
		}
	}
}

func TestPresetsNormalize(t *testing.T) {
	reg := Registry()
	k, _ := reg.Kind(s3kind.KindID)
	for _, p := range s3Providers(t) {
		settings := map[string]any{"accessKeyId": "AK"}
		pv := p.Preset()
		params := map[string]string{}
		for _, pa := range p.Preset().Params {
			if pa.Required {
				params[pa.ID] = "0123456789abcdef0123456789abcdef"
			}
		}
		settings["params"] = params
		if pv.Mode() == s3kind.EndpointRequired {
			settings["endpoint"] = "https://s3.example.com"
		}
		raw, _ := json.Marshal(settings)
		secret := "s"
		d := source.Draft{Name: "n", Provider: p.ID(), Settings: raw,
			Secrets: map[string]*string{s3kind.SecretAccessKey: &secret}}
		if err := k.Normalize(p, &d, source.SecretRequired); err != nil {
			t.Errorf("Normalize(%s, %s): %v", p.ID(), raw, err)
			continue
		}
		s, err := s3kind.DecodeSettings(d.Settings)
		if err != nil {
			t.Errorf("DecodeSettings(%s): %v", d.Settings, err)
			continue
		}
		if s.Region != pv.DefaultRegion {
			t.Errorf("Normalize(%s) region = %q, want the preset's %q", p.ID(), s.Region, pv.DefaultRegion)
		}
		if s.PathStyle != pv.PathStyle {
			t.Errorf("Normalize(%s) pathStyle = %v, want the preset's %v", p.ID(), s.PathStyle, pv.PathStyle)
		}
		if (s.Endpoint == "") != (pv.Mode() == s3kind.EndpointSDKDefault) {
			t.Errorf("Normalize(%s) endpoint = %q, want it empty only in mode %s (mode %s)",
				p.ID(), s.Endpoint, s3kind.EndpointSDKDefault, pv.Mode())
		}
	}
}
