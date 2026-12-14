import { useWorkspaceControllerContext } from "@/hooks/workspace";
import { Navigate, useLocation, useNavigate } from "react-router-dom";
import { roomTaskPath } from "@/models/roomTasks";
import { useScheduledTaskConversation } from "./useScheduledTaskConversation";
import { TasksView } from "./components";

export function TasksPage() {
  const controller = useWorkspaceControllerContext();
  const scheduledEntry = useScheduledTaskConversation();
  const location = useLocation();
  const navigate = useNavigate();

  if (!controller.ready) {
    return null;
  }

  const selected = controller.taskViewProps?.selectedTask;
  if (selected?.assignment_type === "room" && selected.room_id) {
    return <Navigate replace to={roomTaskPath(selected.room_id, selected.id)} />;
  }

  return (
    <TasksView
      {...controller.taskViewProps}
      onCloseTaskDetails={
        location.state?.fromTeamTaskList === true ? () => navigate(-1) : controller.taskViewProps.onCloseTaskDetails
      }
      onSendTextToManager={scheduledEntry.send}
      scheduledTextBusy={scheduledEntry.busy}
      scheduledTextError={scheduledEntry.error}
    />
  );
}
