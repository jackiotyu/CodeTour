import React from "react";

interface BadgeProps {
  label: string;
}

export const StatusBadge = ({ label }: BadgeProps) => {
  return <span className="badge">{label}</span>;
};
