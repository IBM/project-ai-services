// Vite config used by Tiltfile.rag for local development. It reuses vite.config.ts but skips the
// catalog sign-in, because Tiltfile.rag has no catalog (see hack/tilt/vite-dev-auth.js).
import { defineConfig, mergeConfig } from "vite";
import baseConfig from "./vite.config";
// @ts-expect-error plain JS helper outside the UI package
import devAuthStub from "../../hack/tilt/vite-dev-auth.js";

export default defineConfig((env) =>
  mergeConfig(typeof baseConfig === "function" ? baseConfig(env) : baseConfig, {
    plugins: [devAuthStub()],
  }),
);
