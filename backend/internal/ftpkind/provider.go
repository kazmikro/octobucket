package ftpkind

import "octobucket/backend/internal/source"

// Server is a provider of the FTP kind: any FTP or FTPS server.
type Server struct {
	id   string
	info source.Info
}

var _ source.Provider = Server{}

// NewServer returns a provider of an FTP server named by id and info.
func NewServer(id string, info source.Info) Server { return Server{id: id, info: info} }

func (s Server) ID() string { return s.id }

func (Server) Kind() source.KindID { return KindID }

func (s Server) Info() source.Info { return s.info }

// Matrix: files and folders; copies pass through this computer, since FTP
// has no copy command; an existing file is neither written over nor moved
// onto (ftpx cannot keep its access permissions). Buckets and the object
// features do not apply.
func (Server) Matrix() []source.Feature {
	return []source.Feature{
		{ID: source.FeatureBrowse, Status: source.StatusSupported},
		{ID: source.FeatureTransfers, Status: source.StatusSupported},
		{ID: source.FeatureSync, Status: source.StatusSupported},
		{ID: source.FeatureServerCopy, Status: source.StatusPartial, Reason: source.ReasonCopyThroughClient},
		{ID: source.FeatureMove, Status: source.StatusPartial, Reason: source.ReasonMoveNoReplace},
		{ID: source.FeatureReplaceFiles, Status: source.StatusUnsupported, Reason: source.ReasonReplaceRefused},
		{ID: source.FeatureDeleteFolders, Status: source.StatusSupported},
	}
}
