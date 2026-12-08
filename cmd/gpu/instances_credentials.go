package main

import (
	"context"

	"github.com/gpuai-dev/gpuai-oss/internal/apiclient"
)

// credentialsWithheldNote is what a command prints in place of the web console
// password when the API key in use may not read it.
const credentialsWithheldNote = "not shown: this API key is read-only for instances, and the web console password needs a key with the instances:write scope"

// getInstanceForDisplay reads an instance for a command that shows the web
// console login. The login is a shell on the instance, so the API returns it
// only to a key with instances:write. For a read-only key the response is the
// same instance without the password, carrying
// connection.credentials_withheld; withheld is true then, and the caller says
// so in place of the password.
func getInstanceForDisplay(ctx context.Context, client *apiclient.Client, id string) (inst apiclient.Instance, withheld bool, err error) {
	inst, err = client.GetInstanceWithCredentials(ctx, id)
	if err != nil {
		return inst, false, err
	}
	return inst, inst.Connection != nil && inst.Connection.CredentialsWithheld != nil, nil
}
