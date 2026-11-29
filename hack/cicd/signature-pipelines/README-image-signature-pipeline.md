# Image Signature Pipeline

This pipeline builds the container images for a released version of AI Services, publishes them to the `icr.io/ai-services-cicd` registry and signs them. Signing lets users confirm that an image really comes from this project and has not been changed.

The pipeline definition is in [`jenkinsfile-image-signature-pipeline`](./jenkinsfile-image-signature-pipeline).

## When to use it

Run this pipeline after a new version has been released (a Git tag such as `v0.4.0` exists in the [project-ai-services](https://github.com/IBM/project-ai-services) repository) and you need signed container images for that release.

## Before you start

- You need access to the Jenkins server where this pipeline is set up.
- The version you want to sign must already exist as a tag in the GitHub repository.

## How to run it

1. Open the image signature pipeline job in Jenkins.
2. Click **Build with Parameters**.
3. Fill in the parameters:

   | Parameter | Required | What to enter |
   |-----------|----------|---------------|
   | **VERSION** | Yes | The release to build and sign, for example `v0.4.0`. Type it exactly as the tag appears in GitHub, including the leading `v`. |
   | **EXCLUDED_IMAGES** | No | Images you do **not** want to build and sign. Leave it empty to include everything. Separate names with spaces or new lines. |

4. Click **Build**.
5. Wait for the run to finish. You can follow progress on the build page.

### Choosing images to exclude

By default every image is built and signed. If you only need some of them, list the ones to leave out in **EXCLUDED_IMAGES**, using these names:

```
service-base      chatbot-service    digitize-service   extract-service
summarize-service similarity-service translate-service   forecast-service
caddy             litellm            postgres           tools
ai-services       ai-services-mcp    catalog-ui         digitize-ui
chatbot-ui
```

For example, to skip the UI images, enter:

```
catalog-ui digitize-ui chatbot-ui
```

#### Example: build and sign only the `ai-services` image

There is no "include" option, so to build a single image you exclude every other image. To build only `ai-services`, enter all the other names in **EXCLUDED_IMAGES** and leave `ai-services` out:

```
service-base
chatbot-service
digitize-service
extract-service
summarize-service
similarity-service
translate-service
forecast-service
caddy
litellm
postgres
tools
ai-services-mcp
catalog-ui
digitize-ui
chatbot-ui
```

Only `ai-services` is built and signed. The OpenSearch image is picked up from the project files and is not controlled by this setting, so it is still signed.

## What the pipeline does

1. **Gets the code** for the version you entered.
2. **Builds and publishes the images.** Most are built at the same time to save time. The `tools` image is built for three processor types and combined into one image.
3. **Prepares the signing keys and certificates.**
4. **Makes a list of the images to sign.** The OpenSearch image is found automatically from the project files.
5. **Signs each image** in the list.
6. **Checks the signatures** to make sure they are valid.
7. **Saves the results** so you can download them from Jenkins.

## Getting the results

When the run finishes, open the build page in Jenkins and download the files listed under the build's artifacts. The most important one is:

| File | What it is |
|------|------------|
| `cosign.pub` | The public key anyone can use to check the image signatures |

The signatures themselves are stored in the registry next to each image, so there is nothing else to download.

## Checking a signed image (optional)

Anyone with `cosign.pub` can check an image using [cosign](https://docs.sigstore.dev/cosign/installation/):

```bash
cosign verify \
  --key cosign.pub \
  --insecure-ignore-tlog=true \
  icr.io/ai-services-cicd/<image-name>:<tag>
```

A successful check prints details of the signature instead of an error.

## Troubleshooting

| Problem | What to do |
|---------|------------|
| The run stops at the first step and mentions the version or tag | The version you entered does not exist. Check the spelling, including the `v`, and confirm the tag exists in GitHub. |
| The build is marked **Unstable** (yellow) | One or more images could not be built or published. Those images are left out and **not signed**. Open the **Console Output**, look for lines starting with `Failed to build and publish`, then run the pipeline again, or ask the CI/CD team for help. |
| An image you expected is missing from the signed list | Check that its name is not in **EXCLUDED_IMAGES**. |
| Run fails at any other step | Open the build's **Console Output**, find the step marked in red, and share the error with the CI/CD team. |
