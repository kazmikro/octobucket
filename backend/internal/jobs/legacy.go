package jobs

// legacyConnectionType is what EndpointConnection was called in jobs.json
// when only S3 had connections. It is read from files only: clients send
// "connection".
const legacyConnectionType EndpointType = "s3"

// migrateLegacy gives the sides of a job loaded from an older jobs.json
// their current type; true when it changed one, so that the file is saved
// in the current form.
func migrateLegacy(j *Job) bool {
	var changed bool
	for _, e := range []*Endpoint{&j.Source, &j.Dest} {
		if e.Type == legacyConnectionType {
			e.Type = EndpointConnection
			changed = true
		}
	}
	return changed
}
