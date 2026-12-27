// Package ftpserver is the provider of any FTP or FTPS server.
package ftpserver

import (
	"octobucket/backend/internal/ftpkind"
	"octobucket/backend/internal/source"
)

const ID = "ftpserver"

func New() source.Provider {
	return ftpkind.NewServer(ID, source.Info{
		Name:  source.Text{Key: "provider.ftpserver.name", Text: "FTP server"},
		Hint:  source.Text{Key: "provider.ftpserver.hint", Text: "FTP or FTPS"},
		Badge: "FT",
	})
}
