import { Scroll, Text, View } from "nsh";
import type { Store } from "../state/store";
import { colors, Field, font, PillChoice, QuietText, radius, SectionLabel, TextButton } from "../ui";

export function AgentForm(props: { store: Store }) {
  return (
    <Scroll style={{ flex: 1, minHeight: 0 }}>
      <View
        style={{
          width: "100%",
          maxWidth: 620,
          alignSelf: "center",
          padding: 24,
          gap: 14,
        }}
      >
        <View style={{ gap: 4 }}>
          <Text style={{ fontSize: 21, fontWeight: "600", color: colors.foreground }}>
            {props.store.editingAgent() ? "Edit bot" : "New bot"}
          </Text>
          <QuietText>Saved directly to the connected philo-server over /v1/agents.</QuietText>
        </View>

        <View
          style={{
            padding: 16,
            borderRadius: radius.card,
            borderCurve: "continuous",
            borderWidth: 0.5,
            borderColor: colors.border,
            backgroundColor: colors.card,
            gap: 12,
          }}
        >
          <View style={{ gap: 6 }}>
            <SectionLabel label="Name" />
            <Field
              testID="bot-name"
              placeholder="Bot name"
              value={props.store.formName()}
              onChange={(v) => props.store.formName.set(v)}
              onSubmit={() => props.store.saveAgent()}
              inputRef={(r) => props.store.setNameFieldRef(r)}
            />
          </View>

          <View style={{ gap: 6 }}>
            <SectionLabel label="Instructions" />
            <Field
              testID="bot-instructions"
              placeholder="System instructions for this bot"
              multiline
              value={props.store.formInstructions()}
              onChange={(v) => props.store.formInstructions.set(v)}
              style={{ minHeight: 96, paddingVertical: 10 }}
            />
          </View>

          <View style={{ gap: 6 }}>
            <SectionLabel label="Default model ID" />
            <Field
              testID="bot-model"
              placeholder="Optional override (uses brain.primary role binding when empty)"
              value={props.store.formModel()}
              onChange={(v) => props.store.formModel.set(v)}
            />
          </View>
        </View>

        <View
          style={{
            padding: 16,
            borderRadius: radius.card,
            borderCurve: "continuous",
            borderWidth: 0.5,
            borderColor: colors.border,
            backgroundColor: colors.card,
            gap: 12,
          }}
        >
          <View style={{ gap: 6 }}>
            <SectionLabel label="Sandbox hand" />
            <View style={{ flexDirection: "row", flexWrap: "wrap", gap: 6 }}>
              <Each of={props.store.hands().sandboxDrivers} key={(d) => d}>
                {(driver) => (
                  <PillChoice
                    testID={`sandbox-driver-${driver()}`}
                    label={driver()}
                    active={props.store.formSandboxDriver() === driver()}
                    onPress={() => props.store.formSandboxDriver.set(driver())}
                  />
                )}
              </Each>
            </View>
          </View>

          <View style={{ gap: 6 }}>
            <SectionLabel label="Coding hand" />
            <View style={{ flexDirection: "row", flexWrap: "wrap", gap: 6 }}>
              <Each of={props.store.hands().codingDrivers} key={(d) => d}>
                {(driver) => (
                  <PillChoice
                    testID={`coding-driver-${driver()}`}
                    label={driver()}
                    active={props.store.formCodingDriver() === driver()}
                    onPress={() => props.store.formCodingDriver.set(driver())}
                  />
                )}
              </Each>
            </View>
          </View>
        </View>

        <View style={{ flexDirection: "row", gap: 8, paddingTop: 4 }}>
          <TextButton
            testID="save-bot-btn"
            label="Save bot"
            filled
            disabled={props.store.sending()}
            onPress={() => props.store.saveAgent()}
          />
          <TextButton
            testID="cancel-bot-btn"
            label="Cancel"
            onPress={() => props.store.openChat()}
          />
        </View>
      </View>
    </Scroll>
  );
}
