import { Button, Text } from "agentui/native";
import {
  colorScheme,
  createMotion,
  type JSX,
  mount,
  reduceMotion,
  Storage,
  setColorScheme,
  signal,
  View,
} from "nsh";
import { Window } from "nsh/desktop";
import { FirstLaunchBrand } from "./src/brand/FirstLaunchBrand.tsx";
import {
  BrandMark,
  Critter,
  DoodleBox,
  DrawnMark,
  InkDots,
  type Mood,
  StepDots,
  Tie,
} from "./src/brand/index.ts";
import { boil } from "./src/brand/motion.ts";
import { paper } from "./src/brand/palette.ts";

function Cell(props: { label: string; children?: JSX.Element }) {
  return (
    <View
      style={{ width: 240, height: 240, alignItems: "center", justifyContent: "center", gap: 20 }}
    >
      {props.children}
      <Text size="sm" tone="muted">
        {props.label}
      </Text>
    </View>
  );
}

mount(() => {
  setColorScheme("light");
  const step = signal(0),
    tied = signal(false);
  const layers = [0, 1, 2].map((i) => boil(i, () => true));
  const landing = createMotion();
  queueMicrotask(async () => {
    if (reduceMotion()) {
      const start = Date.now();
      await landing.play({ duration: 10000, keyframes: { translateX: [0, 80] } });
      await Storage.setItem(
        "brand-motion",
        JSON.stringify({
          elapsed: Date.now() - start,
          x: await landing.translateX.getValue(),
          takes: await Promise.all(layers.map((layer) => layer.opacity.getValue())),
        }),
      );
    }
    await Storage.setItem("brand-ready", "true");
  });
  return (
    <Window id="brand" title="Vandra brand" defaultSize={{ width: 1080, height: 860 }}>
      <View style={{ flex: 1, padding: 24, gap: 12, backgroundColor: paper() }}>
        <View class="flex-row items-center gap-4">
          <Text weight="semibold">Vandra · Native brand</Text>
          <Button
            testID="appearance"
            variant="outline"
            onPress={() => setColorScheme(colorScheme() === "dark" ? "light" : "dark")}
          >
            Appearance
          </Button>
          <Button
            testID="step"
            variant="outline"
            onPress={() => {
              step.set((step() + 1) % 3);
              tied.set(!tied());
            }}
          >
            Next step
          </Button>
          <Text size="sm" tone="muted">
            {reduceMotion() ? "Reduced motion" : "Motion enabled"}
          </Text>
        </View>
        <View style={{ flexDirection: "row", flexWrap: "wrap" }}>
          <Cell label="Still · wait · open">
            <View class="flex-row gap-4">
              <BrandMark size={48} />
              <BrandMark size={48} state="wait" />
              <BrandMark size={48} state="open" />
            </View>
          </Cell>
          <Cell label="Draw · fill · boil">
            <DrawnMark size={112} drawn />
          </Cell>
          <Cell label="Drawn box">
            <DoodleBox width={128} height={84} draw boil>
              <Text>Welcome</Text>
            </DoodleBox>
          </Cell>
          <Cell label="Ink dots · step dots">
            <InkDots />
            <StepDots at={step()} />
          </Cell>
          {(["looking", "happy", "sad", "asleep"] as Mood[]).map((mood, i) => (
            <Cell label={mood}>
              <Critter id={["claude", "codex", "pi", "agy"][i]} mood={mood} size={72} />
            </Cell>
          ))}
          <Cell label="Sheltered">
            <View style={{ paddingTop: 72 }}>
              <Critter id="claude" mood="happy" size={72} umbrella />
            </View>
          </Cell>
          <Cell label="Live · tied">
            <Tie width={160} tied={tied()} live />
            <Tie width={160} tied={!tied()} live />
          </Cell>
          <Cell label="First launch">
            <FirstLaunchBrand busy={false} />
          </Cell>
          <Cell label="Outline">
            <DrawnMark size={112} drawn={false} />
          </Cell>
        </View>
      </View>
    </Window>
  );
});
