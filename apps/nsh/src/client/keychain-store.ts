import { IdentityKeychain } from "vandra-keychain";
import { type IdentityStore, identityDeviceStore } from "./identity-store.ts";

export function keychainIdentityStore(account = "primary"): IdentityStore {
  return {
    load: () => IdentityKeychain.read(account),
    save: (value, expected) => IdentityKeychain.write(account, value, expected),
    delete: (expected) => IdentityKeychain.remove(account, expected),
  };
}
export const keychainDeviceStore = (account = "primary") =>
  identityDeviceStore(keychainIdentityStore(account));
