// pastFirstLook goes on from a device's first look at a machine, which
// takes the whole screen once per machine, to where the test is headed.
export async function pastFirstLook(page, landed) {
  const go = page.getByRole("button", { name: "Continue", exact: true });
  await go.or(landed).first().waitFor();
  if (await go.isVisible()) await go.click();
  await landed.first().waitFor();
}
