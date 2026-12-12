// LOCAL DEVELOPMENT ONLY (Tiltfile.rag): replaces a UI's src/services/auth.(js|ts) with an
// always-signed-in stub, as there is no catalog to sign in to.
const STUB = `
export const CALLBACK_PATH = '/auth/callback';
export const getServiceToken = () => 'local-dev';
export const setServiceToken = () => {};
export const clearServiceToken = () => {};
export const isTokenExpiringSoon = () => false;
export const signedInJustNow = () => false;
export const getCatalogUiBaseUrl = () => '';
export const startLoginFlow = async () => {};
export const exchangeAuthCode = async () => '/';
export const subscribeLoginError = () => () => {};
`;
const ID = '\0dev-auth-stub';

export default () => ({
  name: 'dev-auth-stub',
  enforce: 'pre',
  async resolveId(source, importer, options) {
    if (!importer || !/(^|\/)auth(\.[jt]s)?$/.test(source)) return null;
    const r = await this.resolve(source, importer, { ...options, skipSelf: true });
    return r && /\/src\/services\/auth\.[jt]s$/.test(r.id) ? ID : null;
  },
  load: (id) => (id === ID ? STUB : null),
});
