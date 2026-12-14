# Digitize Service UI

A modern React application built with IBM Carbon Design System to provide a user interface for the Digitize Service.

## Features

- **Document Upload**: Upload PDF, DOCX, HTML, Markdown, or text documents for ingestion or digitization
- **Job Monitoring**: Track the status of document processing jobs
- **Document Management**: View, search, and manage processed documents
- **IBM Carbon Design**: Professional UI with IBM's design system

## Prerequisites

- Node.js 18+ and npm
- Running instance of the Digitize Service backend (services/digitize/app.py) on port 4000

## Installation

1. Navigate to the ui/digitize directory:

```bash
cd ui/digitize
```

2. Install dependencies:

```bash
npm install
```

## Configuration

The application uses environment variables for configuration.

### Quick Setup

1. Copy the example environment file:

```bash
cp .env.example .env.local
```

2. Edit `.env.local` to configure your API target:

```env
VITE_API_TARGET=http://localhost:4000
VITE_PORT=3000
```

### Available Configuration Options

- **VITE_API_TARGET**: Backend API URL (default: `http://localhost:4000`)
- **VITE_PORT**: Development server port (default: `3000`)

For detailed configuration instructions, see [.env.README.md](.env.README.md).

### Examples

**Local backend (default):**

```env
VITE_API_TARGET=http://localhost:4000
```

**Remote development server:**

```env
VITE_API_TARGET=http://dev-server.example.com:4000
```

**Note**: Changes to environment variables require restarting the dev server.

## Running the Application

### Development Mode

Start the development server:

```bash
npm run dev
```

The application will be available at `http://localhost:3000`

### Production Build

Build the application for production:

```bash
npm run build
```

Preview the production build:

```bash
npm run preview
```

## Usage

### Upload Documents

1. Navigate to the "Upload Documents" tab
2. Select operation type:
   - **Ingestion**: Process and store documents in vector database
   - **Digitization**: Convert documents to text/markdown/JSON format
3. For digitization, select output format (JSON, Markdown, or Text)
4. Select PDF, DOCX, HTML, MD, or TXT file(s) to upload
5. Click "Upload" to start processing

### Monitor Jobs

1. Navigate to the "Job Monitor" tab
2. View all processing jobs with their status
3. Click "View Details" to see job information
4. Use "Refresh" to update the job list

### Manage Documents

1. Navigate to the "Documents" tab
2. Search for documents by name
3. View document content by clicking the view icon
4. Delete documents by clicking the trash icon
5. Use pagination to browse through documents

## API Endpoints

The UI communicates with the following backend endpoints:

- `POST /v1/documents` - Upload documents
- `GET /v1/documents/jobs` - List all jobs
- `GET /v1/documents/jobs/{job_id}` - Get job details
- `GET /v1/documents` - List documents
- `GET /v1/documents/{doc_id}` - Get document metadata
- `GET /v1/documents/{doc_id}/content` - Get document content
- `DELETE /v1/documents/{doc_id}` - Delete document
- `DELETE /v1/documents?confirm=true` - Bulk delete documents

## Technology Stack

- **React 19**: Modern React with hooks
- **IBM Carbon Design System**: Professional UI components
- **Vite**: Fast build tool and dev server
- **React Router**: Client-side routing
- **Axios**: HTTP client for API calls
- **Sass**: CSS preprocessing

## Project Structure

```
ui/digitize/
├── src/
│   ├── components/          # Reusable UI components
│   │   ├── DocumentUpload.jsx
│   │   ├── JobMonitor.jsx
│   │   └── DocumentList.jsx
│   ├── pages/              # Page components
│   │   └── HomePage.jsx
│   ├── services/           # API service layer
│   │   └── api.js
│   ├── App.jsx            # Main application component
│   ├── App.scss           # Global styles
│   └── main.jsx           # Application entry point
├── index.html             # HTML template
├── vite.config.ts         # Vite configuration
└── package.json           # Project dependencies
```

## Development

### Adding New Features

1. Create new components in `src/components/`
2. Add API methods in `src/services/api.js`
3. Update routes in `src/App.jsx` if needed
4. Follow IBM Carbon Design System guidelines

### Styling

The application uses IBM Carbon Design System's theming. Global styles are in `src/App.scss`. Component-specific styles should use Carbon's utility classes or be scoped to the component.

## Troubleshooting

### Backend Connection Issues

If you see connection errors:

1. Ensure the backend service is running on port 4000
2. Check the proxy configuration in `vite.config.ts`
3. Verify CORS settings on the backend

### Build Issues

If you encounter build errors:

1. Delete `node_modules` and `package-lock.json`
2. Run `npm install` again
3. Clear Vite cache: `rm -rf node_modules/.vite`

## License

This project is part of the IBM Project AI Services.

## Known Dependency Notes

### `react-table` override in `package.json`

`@carbon/ibm-products` depends internally on `react-table@7.8.0`, which is the last release of the v7 line and does not declare React 19 peer support. The `overrides` block forces React 19 for `react-table` to silence the `ERESOLVE` warning during `npm install`.

`react-table` v7 is unmaintained — in v8 it was moved to `@tanstack/react-table`, which Carbon has not yet adopted. **Remove this override once `@carbon/ibm-products` migrates to `@tanstack/react-table`.**

### `minimatch` override in `package.json`

`eslint` and `typescript-eslint` (via `@typescript-eslint/typescript-estree`) depend on `minimatch@10`, which is affected by a denial-of-service advisory ([GHSA-g3hv-75wg-m249](https://github.com/advisories/GHSA-g3hv-75wg-m249)) fixed in `11.0.1`. The `overrides` block forces `minimatch@^11.0.4` so `npm audit` stays clean. `minimatch@11` requires Node `20 || >=22`.

ESLint 10 does not fix this on its own, because it still depends on `minimatch@10`, and `eslint-plugin-react` does not yet support ESLint 10. **Remove this override once `eslint` and `typescript-eslint` depend on `minimatch@>=11.0.1`.**

### `es-toolkit` override in `package.json`

`es-toolkit` is a transitive dependency of `@carbon/react`, whose declared range (`^1.27.0`) still allows older releases. The `overrides` block enforces `es-toolkit@^1.53.2` so a regenerated lockfile cannot resolve to an older version.

**Remove this override once `@carbon/react` raises its own `es-toolkit` minimum to `^1.53.2` or higher.**

### `form-data` override in `package.json`

`form-data` is a transitive dependency of `axios`, whose declared range (`^4.0.6`) allows older releases. The `overrides` block enforces `form-data@^4.0.7` so a regenerated lockfile cannot resolve to an older version.

**Remove this override once `axios` raises its own `form-data` minimum to `^4.0.7` or higher.**

---
