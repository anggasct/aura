package appchannel

import (
	"github.com/anggasct/aura/internal/platform/configcontrol"
)

func ValidateGlobalConfigPatch(patch map[string]any, secretScopeLookup configcontrol.SecretScopeLookup) error {
	return configcontrol.ValidateGlobalPatchMap(patch, secretScopeLookup)
}

func VerifyGlobalRevisionEnvelope(
	env *configcontrol.GlobalRevisionEnvelope,
	ownerPubAlg string,
	ownerPubB64 string,
	secretScopeLookup configcontrol.SecretScopeLookup,
) error {
	partitionCheck := func(patchJSON string) error {
		return configcontrol.ValidateGlobalPatchJSON(patchJSON, secretScopeLookup)
	}
	return configcontrol.VerifyGlobalEnvelope(env, ownerPubAlg, ownerPubB64, partitionCheck)
}
