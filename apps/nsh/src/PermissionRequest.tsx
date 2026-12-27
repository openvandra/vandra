import { Uncertain } from "@openvandra/keywire/state";
import type { Request } from "@vandra/app";
import { cleanup, computed, effect, signal } from "nsh";
import type { NativeClient, Snapshot } from "./client/client.ts";
import { StartRequest } from "./StartRequest.tsx";
import { t } from "./views/messages.ts";
import { PermissionView } from "./views/PermissionView.tsx";
import { QuestionsView } from "./views/QuestionsView.tsx";
import { SecretView } from "./views/SecretView.tsx";

export function PermissionRequest(props: {
  client: NativeClient;
  request: Request;
  connected: boolean;
  snapshot: Snapshot;
  originNode?: string;
  originSession?: string;
}) {
  const originNode = (props.originNode ?? props.snapshot.nodeId) || undefined;
  const originSession = (props.originSession ?? props.snapshot.selected) || undefined;
  const pending = signal(false);
  const uncertain = signal(false);
  const accepted = signal(false);
  const error = signal("");
  const answer = async (submit: () => Promise<void>) => {
    if (pending() || accepted() || uncertain()) return;
    pending.set(true);
    error.set("");
    try {
      await submit();
      accepted.set(true);
    } catch (cause) {
      if (cause instanceof Uncertain) uncertain.set(true);
      error.set(
        cause instanceof Uncertain
          ? "The outcome is not confirmed. Waiting for the Node’s recorded answer."
          : String(cause),
      );
    } finally {
      pending.set(false);
    }
  };
  // What was typed of a secret is gone by now. If the Node still asks for it,
  // it can be given again: should the first one arrive yet, the Node takes one.
  // The client waits for the connection, which may come and go between two
  // frames; and what else the snapshot brings must not start this over.
  const lost = computed(() =>
    uncertain() && props.request.kind.case === "secret" ? props.request.id : "",
  );
  effect(() => {
    const id = lost();
    if (!id) return;
    cleanup(
      props.client.stillAsked(
        id,
        () => {
          uncertain.set(false);
          error.set(t("secret.again"));
        },
        originNode,
      ),
    );
  });
  return (
    <If
      when={props.request.kind.case === "questions"}
      else={
        <If
          when={props.request.kind.case === "start"}
          else={
            <If
              when={props.request.kind.case === "secret"}
              else={
                <PermissionView
                  request={props.request}
                  connected={props.connected}
                  pending={pending()}
                  accepted={accepted()}
                  uncertain={uncertain()}
                  error={error()}
                  onAnswer={(option) =>
                    void answer(() =>
                      props.client.answer(props.request.id, option, originNode, originSession),
                    )
                  }
                />
              }
            >
              <SecretView
                request={props.request}
                connected={props.connected}
                pending={pending()}
                accepted={accepted()}
                uncertain={uncertain()}
                error={error()}
                onAnswer={(values) =>
                  void answer(() =>
                    props.client.answerSecret(props.request.id, values, originNode, originSession),
                  )
                }
              />
            </If>
          }
        >
          <StartRequest
            request={props.request}
            nodeId={props.snapshot.nodeResourceId}
            agents={props.snapshot.agents}
            providers={props.snapshot.providers}
            projects={props.snapshot.projects}
            connected={props.connected}
            pending={pending()}
            accepted={accepted()}
            uncertain={uncertain()}
            error={error()}
            nodeName={
              props.request.kind.case === "start" &&
              props.request.kind.value.choice?.node === props.client.snapshot.nodeResourceId
                ? props.client.snapshot.nodeName
                : props.request.kind.case === "start"
                  ? (props.request.kind.value.choice?.node ?? "Node")
                  : "Node"
            }
            onAnswer={(choice) =>
              void answer(() =>
                props.client.answerStart(
                  props.request.id,
                  choice,
                  false,
                  originNode,
                  originSession,
                ),
              )
            }
          />
        </If>
      }
    >
      <QuestionsView
        request={props.request}
        connected={props.connected}
        pending={pending()}
        accepted={accepted()}
        uncertain={uncertain()}
        error={error()}
        onAnswer={(answers) =>
          void answer(() =>
            props.client.answerQuestions(props.request.id, answers, originNode, originSession),
          )
        }
      />
    </If>
  );
}
