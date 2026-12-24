package thinkingcore

// Stores describes ext.StoresPack.
var Stores = []Func{
	{Name: "stores.list", Signature: "def list() -> list[dict]", Doc: "List the indexed documents: [{'id': str, 'title': str, 'chunkCount': int}]."},
	{Name: "stores.read", Signature: "def read(document_id: str) -> str", Doc: "Full text of one document by id. An unknown id gives an empty string."},
}
