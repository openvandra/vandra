import { clearDeviceCaches, type Device, deviceStore } from "./device.ts";

export async function forgetDevice(device?: Device): Promise<void> {
  await (device ? device.forget() : deviceStore.clear());
  await clearDeviceCaches();
}
