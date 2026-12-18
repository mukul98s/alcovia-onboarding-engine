-- Stage 5: default onboarding question tree. Admins edit it from the panel.
-- show_if conditions refer to earlier questions: {"question_id": ["allowed", "answers"]}.

INSERT INTO questions (id, position, prompt, kind, options, show_if) VALUES
('exam_prep', 1, 'Are you preparing for a competitive exam?', 'single_choice',
 '[{"value": "yes", "label": "Yes"}, {"value": "no", "label": "No"}]', '{}'),

('exam_name', 2, 'Which exam are you preparing for?', 'single_choice',
 '[{"value": "jee", "label": "JEE"}, {"value": "neet", "label": "NEET"},
   {"value": "cuet", "label": "CUET"}, {"value": "other", "label": "Something else"}]',
 '{"exam_prep": ["yes"]}'),

('study_hours', 3, 'How many hours do you study on a typical day?', 'single_choice',
 '[{"value": "lt2", "label": "Less than 2"}, {"value": "h2to4", "label": "2 to 4"},
   {"value": "gt4", "label": "More than 4"}]',
 '{"exam_prep": ["yes"]}'),

('interests', 4, 'What are you most interested in? Pick all that apply.', 'multi_choice',
 '[{"value": "business", "label": "Business & entrepreneurship"}, {"value": "tech", "label": "Technology"},
   {"value": "design", "label": "Design & arts"}, {"value": "sports", "label": "Sports"},
   {"value": "science", "label": "Science & research"}]', '{}'),

('business_idea', 5, 'Do you already have a business idea?', 'single_choice',
 '[{"value": "yes", "label": "Yes, I have one"}, {"value": "exploring", "label": "Still exploring"},
   {"value": "no", "label": "Not yet"}]',
 '{"interests": ["business"]}'),

('business_desc', 6, 'Tell us about your idea in a sentence or two.', 'text', '[]',
 '{"business_idea": ["yes"]}'),

('health_goal', 7, 'Which healthy habit do you want to build first?', 'single_choice',
 '[{"value": "sleep", "label": "Better sleep"}, {"value": "fitness", "label": "Daily exercise"},
   {"value": "screen", "label": "Less screen time"}, {"value": "diet", "label": "Eating well"}]', '{}'),

('mentor_focus', 8, 'What should your mentor help with first?', 'single_choice',
 '[{"value": "exam_strategy", "label": "Exam strategy", "show_if": {"exam_prep": ["yes"]}},
   {"value": "launch", "label": "Launching my business", "show_if": {"business_idea": ["yes", "exploring"]}},
   {"value": "career", "label": "Choosing a career path"},
   {"value": "habits", "label": "Building study habits"}]', '{}');
