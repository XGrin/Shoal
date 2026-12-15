package client

import (
	"context"
	"errors"

	"github.com/XGrin/Shoal/internal/projectdir"
	"github.com/XGrin/Shoal/internal/protocol"
)

// ProjectFolders keeps all pages on the same connection and leaves path handling to the host.
func (c *EngineClient) ProjectFolders(ctx context.Context, host, path string) (protocol.FolderListing, error) {
	rpc, err := c.connectedRPC(host)
	if err != nil {
		return protocol.FolderListing{}, err
	}
	return collectFolders(ctx, path, func(ctx context.Context, q protocol.FolderQuery) (protocol.FolderListing, error) {
		call, cancel := withDefaultTimeout(ctx, c.opts.RPCTimeout)
		defer cancel()
		var page protocol.FolderListing
		err := rpc.Call(call, protocol.MethodWorkspaceFolders, q, &page)
		return page, mapRPCError(err)
	})
}

func LocalProjectFolders(ctx context.Context, path string) (protocol.FolderListing, error) {
	return collectFolders(ctx, path, projectdir.List)
}

func collectFolders(ctx context.Context, path string, list func(context.Context, protocol.FolderQuery) (protocol.FolderListing, error)) (protocol.FolderListing, error) {
	q := protocol.FolderQuery{Path: path}
	var out protocol.FolderListing
	for {
		page, err := list(ctx, q)
		if err != nil {
			return protocol.FolderListing{}, err
		}
		if page.Path == "" || q.After != "" && page.Path != out.Path || page.Next != "" && page.Next <= q.After {
			return protocol.FolderListing{}, errors.New("invalid folder page")
		}
		out.Path, out.Parent = page.Path, page.Parent
		out.Folders = append(out.Folders, page.Folders...)
		if page.Next == "" {
			return out, nil
		}
		q.Path, q.After = page.Path, page.Next
	}
}
