package api

// minimalSpec is a small OpenAPI 3.0 document exercising the parse → IR →
// starter-config paths that the HTTP /validate endpoint also covers. The
// POST + GET + DELETE group is a complete CRUD mapping, so the transformer
// infers a managed resource (not just an action).
const minimalSpec = `openapi: 3.0.1
info:
  title: Pet Store
  version: 1.0.0
paths:
  /pets:
    post:
      operationId: createPet
      responses:
        "201":
          description: created
  /pets/{id}:
    get:
      operationId: getPet
      responses:
        "200":
          description: ok
    delete:
      operationId: deletePet
      responses:
        "204":
          description: deleted
`
