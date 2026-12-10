package agent

import (
	"context"
	"errors"
	"os"
	"path/filepath"

	"virtualization-platform/backend/media"
	"virtualization-platform/compute-engine"
	"virtualization-platform/storage-engine"
)

type ISODeleteResult struct {
	Disposition string `json:"disposition"`
}

func removeLibraryISO(ctx context.Context, ref compute.ExternalISO, importer *media.Downloader) (ISODeleteResult, error) {
	var result ISODeleteResult
	err := importer.WithLibraryDeletion(func() error {
		return compute.WithDefinitionLock(ctx, compute.DefinitionsDir, true, func() error {
			removed, err := compute.RemoveLibraryISO(ctx, ref, func(target os.FileInfo) error {
				machines, err := compute.List(compute.DefinitionsDir)
				if err != nil {
					return err
				}
				return checkLibraryISOReferences(machines, ref, target, compute.MediaDir, compute.OpenExternalISO)
			})
			result.Disposition = "absent"
			if removed {
				result.Disposition = "removed"
			}
			return isoLibraryError(err)
		})
	})
	var failure media.Error
	if errors.As(err, &failure) {
		return ISODeleteResult{}, VMError{failure.Code}
	}
	return result, err
}

func checkLibraryISOReferences(machines []compute.Definition, ref compute.ExternalISO, target os.FileInfo, directory string,
	openExternal func(compute.ExternalISO) (*os.File, error),
) error {
	for _, machine := range machines {
		attachment := machine.AttachedISO()
		switch {
		case (!attachment.Temporary && attachment.Name == ref.Path && attachment.StorageID == ref.LocalStorageID()) ||
			(attachment.External.Store == ref.Store && attachment.External.Path == ref.Path):
			return VMError{"iso_delete_in_use"}
		case attachment.External != (compute.ExternalISO{}):
			file, err := openExternal(attachment.External)
			if err != nil {
				return VMError{"iso_delete_reference_unknown"}
			}
			info, err := file.Stat()
			file.Close()
			if err != nil {
				return VMError{"iso_delete_reference_unknown"}
			}
			if os.SameFile(info, target) {
				return VMError{"iso_delete_in_use"}
			}
		case attachment.Name != "":
			location := directory
			if attachment.StorageID != "" {
				location = storage.ManagedISOStorePath(attachment.StorageID)
			}
			path := filepath.Join(location, attachment.Name)
			if attachment.Temporary {
				path = filepath.Join(location, compute.MediaCacheName, attachment.SHA256+".iso")
			}
			info, err := os.Stat(path)
			if err == nil && os.SameFile(info, target) {
				return VMError{"iso_delete_in_use"}
			}
			if err != nil && !errors.Is(err, os.ErrNotExist) {
				return VMError{"iso_delete_reference_unknown"}
			}
		}
	}
	return nil
}

func (c *Client) DeleteISO(ctx context.Context, agentID string, ref compute.ExternalISO) (ISODeleteResult, error) {
	var result ISODeleteResult
	if !ValidID(agentID) || !ref.Removable() {
		return result, VMError{"iso_library_invalid"}
	}
	err := c.jsonOperation(ctx, agentID, "/v1/iso-library/"+agentID+"/remove", ref, &result)
	if err == nil && result.Disposition != "removed" && result.Disposition != "absent" {
		err = ErrProtocol
	}
	return result, err
}
