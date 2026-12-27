// Package sftpserver is the provider of any SSH server with SFTP.
package sftpserver

import (
	"octobucket/backend/internal/sftpkind"
	"octobucket/backend/internal/source"
)

const ID = "sftpserver"

func New() source.Provider {
	return sftpkind.NewServer(ID, source.Info{
		Name:  source.Text{Key: "provider.sftpserver.name", Text: "SFTP server"},
		Hint:  source.Text{Key: "provider.sftpserver.hint", Text: "Files over SSH"},
		Badge: "SF",
	})
}
