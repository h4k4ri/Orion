# docs-site

Site de documentacao do Orion em `Astro Starlight`.

Comandos:

```bash
npm install
npm run dev
npm run build
```

O diretorio `docs/` continua sendo a documentacao de engenharia interna do repositorio. O `docs-site/` e a camada publicada de documentacao.

## API Reference

A referencia interativa da API do `orion-api` (v12 e rotas legadas) fica em
`/api-reference/` e e renderizada com `@scalar/astro` a partir de
`public/openapi.yaml`. O arquivo OpenAPI tambem e servido diretamente em
`/openapi.yaml`.
