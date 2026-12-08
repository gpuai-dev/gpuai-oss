# InstanceConnectionCredentialsWithheld

Present only when include=credentials was sent, the instance has a web console password, and the API key may not read it. The password is returned only to a key with instances write access; a key that can only read gets the same 200 without app_password and with this object saying why.

## Properties

Name | Type | Description | Notes
------------ | ------------- | ------------- | -------------
**reason** | **str** | Stable code. &#x60;insufficient_scope&#x60; is the only value. | [optional] 
**required_scope** | **str** | The scope a key needs to read the password, &#x60;instances:write&#x60;. | [optional] 
**detail** | **str** | The same explanation for a person. | [optional] 

## Example

```python
from gpuai_sdk.models.instance_connection_credentials_withheld import InstanceConnectionCredentialsWithheld

# TODO update the JSON string below
json = "{}"
# create an instance of InstanceConnectionCredentialsWithheld from a JSON string
instance_connection_credentials_withheld_instance = InstanceConnectionCredentialsWithheld.from_json(json)
# print the JSON string representation of the object
print(InstanceConnectionCredentialsWithheld.to_json())

# convert the object into a dict
instance_connection_credentials_withheld_dict = instance_connection_credentials_withheld_instance.to_dict()
# create an instance of InstanceConnectionCredentialsWithheld from a dict
instance_connection_credentials_withheld_from_dict = InstanceConnectionCredentialsWithheld.from_dict(instance_connection_credentials_withheld_dict)
```
[[Back to Model list]](../README.md#documentation-for-models) [[Back to API list]](../README.md#documentation-for-api-endpoints) [[Back to README]](../README.md)


