export interface HttpsForm {
  port: string;
  certFile: string;
  keyFile: string;
}

export interface HttpsErrors {
  port?: "https.invalidPort";
  certFile?: "https.invalidPath";
  keyFile?: "https.invalidPath";
}

export function portOf(listen: string): string {
  return listen.slice(listen.lastIndexOf(":") + 1) || "7443";
}

export const listenOf = (port: string): string => `:${Number(port)}`;

export function validateHttps({ port, certFile, keyFile }: HttpsForm): HttpsErrors {
  const errors: HttpsErrors = {};
  const n = Number(port);
  if (!Number.isInteger(n) || n < 1 || n > 65535) errors.port = "https.invalidPort";
  if (!certFile.startsWith("/")) errors.certFile = "https.invalidPath";
  if (!keyFile.startsWith("/")) errors.keyFile = "https.invalidPath";
  return errors;
}
