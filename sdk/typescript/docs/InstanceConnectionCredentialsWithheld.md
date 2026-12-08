
# InstanceConnectionCredentialsWithheld

Present only when include=credentials was sent, the instance has a web console password, and the API key may not read it. The password is returned only to a key with instances write access; a key that can only read gets the same 200 without app_password and with this object saying why.

## Properties

Name | Type
------------ | -------------
`reason` | string
`requiredScope` | string
`detail` | string

## Example

```typescript
import type { InstanceConnectionCredentialsWithheld } from '@gpuai/sdk'

// TODO: Update the object below with actual values
const example = {
  "reason": null,
  "requiredScope": null,
  "detail": null,
} satisfies InstanceConnectionCredentialsWithheld

console.log(example)

// Convert the instance to a JSON string
const exampleJSON: string = JSON.stringify(example)
console.log(exampleJSON)

// Parse the JSON string back to an object
const exampleParsed = JSON.parse(exampleJSON) as InstanceConnectionCredentialsWithheld
console.log(exampleParsed)
```

[[Back to top]](#) [[Back to API list]](../README.md#api-endpoints) [[Back to Model list]](../README.md#models) [[Back to README]](../README.md)


