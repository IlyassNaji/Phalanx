import packageJson from "../../package.json";

import { t } from "@/i18n";

const currentYear = new Date().getFullYear();

export const APP_CONFIG = {
  name: "PHALANX",
  version: packageJson.version,
  copyright: `© ${currentYear}, PHALANX.`,
  meta: {
    title: "PHALANX",
    description: t("Console for the LLM-driven autonomous penetration testing system"),
  },
};
