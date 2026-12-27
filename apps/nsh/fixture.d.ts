declare module "*.json" {
  const fixture: {
    invite: string;
    relay: string;
    provider: string;
    browser: string;
    voice: string;
    account?: string;
    project: string;
    url: string;
    network: string;
    publicKey: string;
    privateKey: string;
    records: string[];
  };
  export default fixture;
}
