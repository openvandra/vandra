import { expect, open, test } from "nsh/test";

for (const role of ["owner", "guest"]) {
  test(`permission actions return the original option id for the ${role}`, async () => {
    const app = await open("./PermissionProbe.tsx", { width: 1000, height: 800 });
    for (const action of ["allow", "deny"]) {
      const id = `${role}-${action}`;
      await app.press(`id:answer-${id}`);
      await app.waitUntil(() => app.storage()[role] === id);
      expect(app.storage()[role]).toBe(id);
    }
  });
}
