# Starting out with the project

getup the retreival and generate answer service by running

python flask_retrieval.py
and python generate_answer.py

docker build -f Dockerfile -t rag-frontend .

docker run --network="host" -p 3000:3000 rag-frontend:latest

# Getting Started with Vite and React

This project was built with Vite and uses @vitejs/plugin-react for a fast development experience.

## Available Scripts

In the project directory, you can run:

### `npm run dev`

Runs the app in development mode using Vite's development server.\
Open http://localhost:3000 to view it in your browser.

The page will update instantly as you edit your code with Hot Module Replacement (HMR).\

### `npm run build`

Builds the app for production to the build folder. \
It bundles React and your other assets into optimized, minified files for the best performance. \
The build output is ready to be deployed.

### `npm run preview`

Serves the production build locally.
After running npm run build, use this command to test your production output before deploying.
Open http://localhost:3010 to view the production build.

## Known Dependency Notes

### `qs` override in `package.json`

`qs` is a transitive dependency of `express` and `body-parser`, whose declared ranges (`^6.16.x`) still allow older releases. The `overrides` block enforces `qs@^6.17.1` so a regenerated lockfile cannot resolve to an older version.

**Remove this override once `express` and `body-parser` raise their own `qs` minimum to `^6.17.1` or higher.**

### `minimatch` override in `package.json`

`eslint` (via `@eslint/config-array` and `@eslint/eslintrc`) and `eslint-plugin-react` depend on `minimatch@10`, which is affected by a denial-of-service advisory ([GHSA-g3hv-75wg-m249](https://github.com/advisories/GHSA-g3hv-75wg-m249)) fixed in `11.0.1`. The `overrides` block forces `minimatch@^11.0.4` so `npm audit` stays clean. `minimatch@11` requires Node `20 || >=22`.

ESLint 10 does not fix this on its own, because it still depends on `minimatch@10`, and `eslint-plugin-react` does not yet support ESLint 10. **Remove this override once `eslint` and `eslint-plugin-react` depend on `minimatch@>=11.0.1`.**

### `dompurify` override in `package.json`

`dompurify` is a transitive dependency of `@carbon/ai-chat` (via `@carbon/ai-chat-components`), whose declared range (`^3.4.13`) still allows older releases. The `overrides` block enforces `dompurify@^3.5.1` so a regenerated lockfile cannot resolve to an older version.

**Remove this override once `@carbon/ai-chat-components` raises its own `dompurify` minimum to `^3.5.1` or higher.**

### `es-toolkit` override in `package.json`

`es-toolkit` is a transitive dependency of `@carbon/react`, whose declared range (`^1.27.0`) still allows older releases. The `overrides` block enforces `es-toolkit@^1.53.2` so a regenerated lockfile cannot resolve to an older version.

**Remove this override once `@carbon/react` raises its own `es-toolkit` minimum to `^1.53.2` or higher.**

### `form-data` override in `package.json`

`form-data` is a transitive dependency of `axios`, whose declared range (`^4.0.6`) allows older releases. The `overrides` block enforces `form-data@^4.0.7` so a regenerated lockfile cannot resolve to an older version.

**Remove this override once `axios` raises its own `form-data` minimum to `^4.0.7` or higher.**
