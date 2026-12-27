import { colorScheme } from "nsh";
import { INK, PAPER } from "./geometry.ts";
export const ink = () => (colorScheme() === "dark" ? PAPER : INK);
export const paper = () => (colorScheme() === "dark" ? INK : PAPER);
